import { useMemo, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api, type Connection, type Repository } from "../api";
import { errorMessage } from "../api/client";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { timeAgo } from "../lib/time";
import { useFlash } from "../lib/useFlash";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const FLASH_KEYS = ["installed", "requested", "error"] as const;
const FILTER_THRESHOLD = 10;

/** The GitHub identity a connection reviews as: an app's bot user, or an ordinary account. */
function reviewerOf(c: Connection | undefined): { name: string; url?: string; kind: string } | undefined {
  if (c?.githubUser) return { name: `@${c.githubUser.login}`, url: c.githubUser.htmlUrl, kind: "GitHub account" };
  if (c?.github) return { name: `${c.github.slug}[bot]`, url: c.github.htmlUrl, kind: "GitHub App" };
  return undefined;
}

/** Lists the identities that review this organization's repositories, with how many each has. */
function Reviewers({ used }: { used: { connection: Connection; count: number }[] }) {
  return (
    <section className="panel reviewers" aria-label="Reviewers">
      <h2>Reviewers</h2>
      <ul className="reviewer-list">
        {used.map(({ connection: c, count }) => {
          const who = reviewerOf(c);
          if (!who) return null;
          return (
            <li key={c.id} title={who.kind}>
              {who.url ? (
                <a href={who.url} target="_blank" rel="noreferrer">
                  {who.name}
                </a>
              ) : (
                who.name
              )}
              <span className="muted">
                {count} {count === 1 ? "repo" : "repos"}
              </span>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

/** Adds a repository by hand to a GitHub account, which cannot be told by GitHub what it may review. */
function AddRepositoryForm({
  org,
  accounts,
  onAdded,
}: {
  org: string;
  accounts: Connection[];
  onAdded: (repo: Repository) => Promise<void>;
}) {
  const [connectionId, setConnectionId] = useState("");
  const [repository, setRepository] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const selected = accounts.find((a) => a.id === connectionId) ?? accounts[0];
  const login = selected?.githubUser?.login || selected?.name || "the account";

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!selected?.id) return;
    setBusy(true);
    setError(undefined);
    try {
      const repo = await api.importRepository(org, selected.id, repository.trim());
      setRepository("");
      await onAdded(repo);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="panel form" onSubmit={submit} aria-label="Add a repository">
      <h2>Add a repository</h2>
      <p className="muted">
        For a repository where no GitHub App is installed: {login} reviews it through its token. Pull requests there
        are reviewed when asked for, by a <code>/review</code> comment or from the Runs page, not on their own.
      </p>
      {error && <ErrorBanner message={error} />}
      <div className="form-row">
        {accounts.length > 1 && (
          <label className="field field-narrow">
            <span className="field-label">Review as</span>
            <select value={selected?.id ?? ""} onChange={(e) => setConnectionId(e.target.value)}>
              {accounts.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.githubUser?.login || a.name}
                </option>
              ))}
            </select>
          </label>
        )}
        <label className="field">
          <span className="field-label">Repository</span>
          <input
            value={repository}
            onChange={(e) => setRepository(e.target.value)}
            placeholder="owner/name or a GitHub URL"
            spellCheck={false}
            autoCapitalize="none"
            required
          />
        </label>
        <button type="submit" className="btn btn-primary" disabled={busy || !repository.trim()}>
          {busy ? "Checking with GitHub…" : "Add repository"}
        </button>
      </div>
    </form>
  );
}

export function Repositories() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const flash = useFlash(FLASH_KEYS);
  // Polled, so the "checked" time and a poll error of a repository added by hand stay current.
  const repos = useLoad(`repositories:${org.slug}`, () => api.listRepositories(org.slug), 15000);
  const connections = useLoad(`repositories-connections:${org.slug}`, () => api.listConnections(org.slug));
  const installations = useLoad(`repositories-installations:${org.slug}`, () => api.listInstallations(org.slug));
  const accounts = (connections.data?.connections ?? []).filter((c) => c.githubUser);
  // Repository -> installation -> connection: the identity that reviews it.
  const connectionOf = useMemo(() => {
    const byId = new Map((connections.data?.connections ?? []).map((c) => [c.id ?? "", c]));
    const byInstallation = new Map((installations.data ?? []).map((i) => [i.id ?? "", byId.get(i.connectionId ?? "")]));
    return (r: Repository) => byInstallation.get(r.installationId ?? "");
  }, [connections.data, installations.data]);
  const [added, setAdded] = useState<string>();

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

  async function remove(repo: Repository) {
    if (!repo.id) return;
    setActionError(undefined);
    try {
      await api.deleteRepository(org.slug, repo.id);
      await repos.reload();
    } catch (err) {
      setActionError(`Could not remove ${repo.fullName}: ${errorMessage(err)}`);
    }
  }

  const appsPath = `/orgs/${encodeURIComponent(org.slug)}/github-apps`;
  const used = useMemo(() => {
    const counts = new Map<string, { connection: Connection; count: number }>();
    for (const r of all) {
      const c = connectionOf(r);
      if (!c?.id) continue;
      const entry = counts.get(c.id) ?? { connection: c, count: 0 };
      entry.count++;
      counts.set(c.id, entry);
    }
    return [...counts.values()];
  }, [all, connectionOf]);
  // One app alone is what everyone expects; an account, or more than one identity, needs saying.
  const showReviewers = used.length > 1 || used.some((u) => u.connection.githubUser);
  const addForm = canManage && accounts.length > 0 && (
    <AddRepositoryForm
      org={org.slug}
      accounts={accounts}
      onAdded={async (repo) => {
        setAdded(repo.fullName);
        await repos.reload();
      }}
    />
  );
  const top = (addForm || showReviewers) && (
    <div className="side-by-side">
      {addForm}
      {showReviewers && <Reviewers used={used} />}
    </div>
  );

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
        {accounts.length > 0 && " Repositories of a GitHub account are added here, one by one."}
      </p>

      {added && (
        <p className="banner banner-ok" role="status">
          Added {added}. To get a review, comment <code>/review</code> on one of its pull requests, or choose{" "}
          <strong>Review a pull request</strong> on the <Link to={`/orgs/${encodeURIComponent(org.slug)}/runs`}>Runs</Link>{" "}
          page.
        </p>
      )}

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
          <>
            {addForm}
            <div className="empty">
              <h2>No repositories yet</h2>
              <p className="muted">
                Repositories appear here after a GitHub App is installed on an account and connected to this
                organization{accounts.length > 0 ? ", or when you add one above for a GitHub account" : ""}.
              </p>
              <Link className={accounts.length > 0 ? "btn" : "btn btn-primary"} to={appsPath}>
                Go to GitHub Apps
              </Link>
            </div>
          </>
        )
      ) : (
        <>
          {top}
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
                    <th scope="col">Reviewed by</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((r) => {
                    const id = r.id ?? "";
                    const saving = id in pending;
                    const enabled = saving ? pending[id] : !!r.enabled;
                    const who = reviewerOf(connectionOf(r));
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
                        <td className="wrap">
                          <span className="status-cell">
                            {who ? (
                              <span title={who.kind}>
                                {who.url ? (
                                  <a href={who.url} target="_blank" rel="noreferrer">
                                    {who.name}
                                  </a>
                                ) : (
                                  who.name
                                )}
                              </span>
                            ) : (
                              <span className="muted">{r.manual ? "GitHub account" : "GitHub App"}</span>
                            )}
                            {enabled ? (
                              <span className="chip">{r.manual ? "when asked" : "automatically"}</span>
                            ) : (
                              <span className="status-detail">reviews are off</span>
                            )}
                            {r.manual &&
                              (r.pollError ? (
                                <span className="status-detail status-detail-failed">{r.pollError}</span>
                              ) : (
                                enabled && (
                                  <span className="status-detail">
                                    {r.polledAt ? `comments checked ${timeAgo(r.polledAt)}` : "comments not checked yet"}
                                  </span>
                                )
                              ))}
                            {r.manual && canManage && (
                              <ConfirmButton
                                label="Remove"
                                confirmLabel="Remove (with its runs)"
                                onConfirm={() => remove(r)}
                              />
                            )}
                          </span>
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
