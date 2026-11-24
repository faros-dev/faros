import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { api, type Repository } from "../api";
import { errorMessage } from "../api/client";
import { ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useFlash } from "../lib/useFlash";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const FLASH_KEYS = ["installed", "requested", "error"] as const;
const FILTER_THRESHOLD = 10;

export function Repositories() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const flash = useFlash(FLASH_KEYS);
  const repos = useLoad(`repositories:${org.slug}`, () => api.listRepositories(org.slug));

  const [filter, setFilter] = useState("");
  const [actionError, setActionError] = useState<string>();
  // Toggles applied locally before the server confirms them, by repository ID.
  const [pending, setPending] = useState<Record<string, boolean>>({});

  const all = useMemo(
    () => [...(repos.data ?? [])].sort((a, b) => (a.fullName ?? "").localeCompare(b.fullName ?? "")),
    [repos.data],
  );
  const showFilter = all.length > FILTER_THRESHOLD;
  const needle = showFilter ? filter.trim().toLowerCase() : "";
  const visible = needle ? all.filter((r) => (r.fullName ?? "").toLowerCase().includes(needle)) : all;
  const enabledCount = all.filter((r) => (r.id && r.id in pending ? pending[r.id] : r.enabled)).length;

  async function toggle(repo: Repository, enabled: boolean) {
    const id = repo.id;
    if (!id) return;
    setActionError(undefined);
    setPending((p) => ({ ...p, [id]: enabled }));
    try {
      await api.updateRepository(org.slug, id, enabled);
      await repos.reload();
    } catch (err) {
      setActionError(`Could not turn reviews ${enabled ? "on" : "off"} for ${repo.fullName}: ${errorMessage(err)}`);
    } finally {
      // Either the reloaded list now carries the new value, or the change failed
      // and the row falls back to what the server last reported.
      setPending((p) => {
        const { [id]: _done, ...rest } = p;
        return rest;
      });
    }
  }

  const appsPath = `/orgs/${encodeURIComponent(org.slug)}/github-apps`;

  return (
    <>
      <PageHeader
        title="Repositories"
        description="Repositories reagent can read, and whether their pull requests are reviewed."
        actions={
          all.length > 0 ? (
            <Link className="btn" to={appsPath}>
              Manage GitHub Apps
            </Link>
          ) : undefined
        }
      />
      <p className="muted">
        Repositories are enabled automatically when you pick them individually on GitHub. When you grant access to all
        repositories of an account, they start disabled.
      </p>

      {flash.installed !== undefined && (
        <p className="banner banner-ok" role="status">
          Installed. These repositories are now connected.
        </p>
      )}
      {flash.requested !== undefined && (
        <p className="banner banner-warn" role="status">
          The installation needs approval from an owner of that GitHub organization. It will appear here once approved
          and you run Install again.
        </p>
      )}
      {flash.error && <ErrorBanner message={flash.error} />}
      {actionError && <ErrorBanner message={actionError} />}
      {repos.error && <ErrorBanner message={repos.error} onRetry={() => void repos.reload()} />}

      {repos.loading ? (
        <Loading label="Loading repositories" />
      ) : all.length === 0 ? (
        !repos.error && (
          <div className="empty">
            <h2>No repositories yet</h2>
            <p className="muted">
              Repositories appear here after a GitHub App is installed on an account and connected to this organization.
            </p>
            <Link className="btn btn-primary" to={appsPath}>
              Go to GitHub Apps
            </Link>
          </div>
        )
      ) : (
        <>
          {showFilter && (
            <label className="field filter">
              <span className="field-label">Filter</span>
              <input
                type="search"
                value={filter}
                onChange={(e) => setFilter(e.target.value)}
                placeholder="owner/name"
                spellCheck={false}
              />
            </label>
          )}
          <p className="muted" role="status">
            {enabledCount} of {all.length} reviewed
            {needle ? `, ${visible.length} matching the filter` : ""}
          </p>
          {visible.length === 0 ? (
            <p className="empty-inline">No repository matches “{filter.trim()}”.</p>
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Repository</th>
                    <th scope="col">Visibility</th>
                    <th scope="col">Default branch</th>
                    <th scope="col">Reviews</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((r) => {
                    const id = r.id ?? "";
                    const saving = id in pending;
                    const enabled = saving ? pending[id] : !!r.enabled;
                    return (
                      <tr key={id}>
                        <th scope="row">
                          {r.htmlUrl ? (
                            <a href={r.htmlUrl} target="_blank" rel="noreferrer">
                              {r.fullName}
                            </a>
                          ) : (
                            r.fullName
                          )}
                        </th>
                        <td>
                          <span className="chip">{r.private ? "private" : "public"}</span>
                        </td>
                        <td>{r.defaultBranch ? <code>{r.defaultBranch}</code> : <span className="muted">—</span>}</td>
                        <td>
                          <input
                            type="checkbox"
                            role="switch"
                            className="switch"
                            checked={enabled}
                            disabled={!canManage || saving}
                            aria-label={`Review pull requests in ${r.fullName}`}
                            title={canManage ? undefined : "Only organization admins can change this"}
                            onChange={(e) => void toggle(r, e.target.checked)}
                          />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}
