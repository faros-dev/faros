import { useMemo, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api, type Connection, type Repository } from "../api";
import { errorMessage } from "../api/client";
import { useTableFilter } from "../components/filter";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { timeAgo } from "../lib/time";
import { useFlash } from "../lib/useFlash";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const FLASH_KEYS = ["installed", "requested", "error"] as const;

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
        For repositories without the GitHub App. {login} reviews them when asked: comment <code>/review</code> or start
        one from the Runs page.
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

  const [actionError, setActionError] = useState<string>();
  // Toggles applied locally before the server confirms them, by repository ID.
  const [pending, setPending] = useState<Record<string, boolean>>({});
  const [pendingAuto, setPendingAuto] = useState<Record<string, boolean>>({});
  const [pendingIssues, setPendingIssues] = useState<Record<string, boolean>>({});
  const [pendingTracked, setPendingTracked] = useState<Record<string, boolean>>({});

  const all = useMemo(
    () => [...(repos.data ?? [])].sort((a, b) => (a.fullName ?? "").localeCompare(b.fullName ?? "")),
    [repos.data],
  );
  // A switch being saved counts as what it was set to.
  const isOn = (r: Repository) => (r.id && r.id in pending ? pending[r.id] : !!r.enabled);
  // Reviewed without being asked: only an app hears about pull requests.
  const isAuto = (r: Repository) => isOn(r) && !r.manual && (r.id && r.id in pendingAuto ? pendingAuto[r.id] : !!r.autoReview);
  // Follow-ups that wait for a merge are tracked as issues in the repository.
  const hasIssues = (r: Repository) => (r.id && r.id in pendingIssues ? pendingIssues[r.id] : !!r.followUpIssues);
  // Its issues and pull requests are copied for the Issues and Pull requests pages.
  const isTracked = (r: Repository) => (r.id && r.id in pendingTracked ? pendingTracked[r.id] : !!r.itemsTracked);
  const orgPath = `/orgs/${encodeURIComponent(org.slug)}`;
  const repoQuery = (r: Repository) => `?${new URLSearchParams({ repo: r.fullName ?? "" })}`;
  const filter = useTableFilter(all, {
    noun: "repositories",
    text: (r) => [r.fullName, r.defaultBranch, reviewerOf(connectionOf(r))?.name, r.pollError],
    facets: [
      {
        key: "reviews",
        label: "Reviews",
        options: [
          { value: "on", label: "On", test: isOn },
          { value: "off", label: "Off", test: (r) => !isOn(r) },
        ],
      },
      {
        key: "auto",
        label: "Auto review",
        options: [
          { value: "on", label: "On", test: isAuto },
          { value: "off", label: "Off", test: (r) => !isAuto(r) },
        ],
      },
      {
        key: "issues",
        label: "Follow-up issues",
        options: [
          { value: "on", label: "On", test: hasIssues },
          { value: "off", label: "Off", test: (r) => !hasIssues(r) },
        ],
      },
      {
        key: "visibility",
        label: "Visibility",
        options: [
          { value: "public", label: "Public", test: (r) => !r.private },
          { value: "private", label: "Private", test: (r) => !!r.private },
        ],
      },
      {
        key: "by",
        label: "Reviewed by",
        options: [
          { value: "app", label: "GitHub App", test: (r) => !r.manual },
          { value: "account", label: "GitHub account", test: (r) => !!r.manual },
        ],
      },
    ],
  });
  const visible = filter.rows;
  const enabledCount = all.filter(isOn).length;

  async function toggle(repo: Repository, enabled: boolean) {
    const id = repo.id;
    if (!id) return;
    setActionError(undefined);
    setPending((p) => ({ ...p, [id]: enabled }));
    try {
      await api.updateRepository(org.slug, id, { enabled });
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

  async function toggleAuto(repo: Repository, autoReview: boolean) {
    const id = repo.id;
    if (!id) return;
    setActionError(undefined);
    setPendingAuto((p) => ({ ...p, [id]: autoReview }));
    try {
      await api.updateRepository(org.slug, id, { autoReview });
      await repos.reload();
    } catch (err) {
      setActionError(`Could not turn automatic reviews ${autoReview ? "on" : "off"} for ${repo.fullName}: ${errorMessage(err)}`);
    } finally {
      setPendingAuto((p) => {
        const { [id]: _done, ...rest } = p;
        return rest;
      });
    }
  }

  async function toggleTracked(repo: Repository, itemsTracked: boolean) {
    const id = repo.id;
    if (!id) return;
    setActionError(undefined);
    setPendingTracked((p) => ({ ...p, [id]: itemsTracked }));
    try {
      await api.updateRepository(org.slug, id, { itemsTracked });
      if (itemsTracked) await api.syncItems(org.slug, [id]);
      await repos.reload();
    } catch (err) {
      setActionError(`Could not turn tracking ${itemsTracked ? "on" : "off"} for ${repo.fullName}: ${errorMessage(err)}`);
    } finally {
      setPendingTracked((p) => {
        const { [id]: _done, ...rest } = p;
        return rest;
      });
    }
  }

  async function toggleIssues(repo: Repository, followUpIssues: boolean) {
    const id = repo.id;
    if (!id) return;
    setActionError(undefined);
    setPendingIssues((p) => ({ ...p, [id]: followUpIssues }));
    try {
      await api.updateRepository(org.slug, id, { followUpIssues });
      await repos.reload();
    } catch (err) {
      setActionError(`Could not turn follow-up issues ${followUpIssues ? "on" : "off"} for ${repo.fullName}: ${errorMessage(err)}`);
    } finally {
      setPendingIssues((p) => {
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
        description="Where pull requests are reviewed."
        actions={
          all.length > 0 ? (
            <Link className="btn" to={appsPath}>
              Manage GitHub Apps
            </Link>
          ) : undefined
        }
      />
      <p className="muted">
        Repositories you pick one by one on GitHub start with reviews on. With access to all repositories, they start
        off. With auto review off, a pull request is reviewed only when someone comments <code>/review</code>. With
        follow-up issues on, a follow-up that waits for a pull request to be merged is tracked as an issue in the
        repository: closing it drops the follow-up, and the pull request the reviewer opens for it closes it.
      </p>

      {added && (
        <p className="banner banner-ok" role="status">
          Added {added}. Comment <code>/review</code> on a pull request, or start a review from{" "}
          <Link to={`/orgs/${encodeURIComponent(org.slug)}/runs`}>Runs</Link>.
        </p>
      )}

      {flash.installed !== undefined && (
        <p className="banner banner-ok" role="status">
          Installed. These repositories are now connected.
        </p>
      )}
      {flash.requested !== undefined && (
        <p className="banner banner-warn" role="status">
          An owner of that GitHub organization has to approve the installation. Then run Install again.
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
                Install the GitHub App on an account{accounts.length > 0 ? ", or add a repository above" : ""}.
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
          <p className="muted" role="status">
            {enabledCount} of {all.length} reviewed
          </p>
          {filter.bar}
          {visible.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Repository</th>
                    <th scope="col">Open</th>
                    <th scope="col">Tracking</th>
                    <th scope="col">Visibility</th>
                    <th scope="col">Default branch</th>
                    <th scope="col">Reviews</th>
                    <th scope="col">Auto review</th>
                    <th scope="col">Follow-up issues</th>
                    <th scope="col">Reviewed by</th>
                  </tr>
                </thead>
                <tbody>
                  {visible.map((r) => {
                    const id = r.id ?? "";
                    const saving = id in pending;
                    const enabled = saving ? pending[id] : !!r.enabled;
                    const who = reviewerOf(connectionOf(r));
                    const auto = isAuto(r);
                    const autoWhy = r.manual
                      ? "Needs a GitHub App. This repository is reviewed when asked."
                      : !enabled
                        ? "Reviews are off"
                        : canManage
                          ? undefined
                          : "Admins only";
                    return (
                      <tr key={id}>
                        <th scope="row">
                          <span className="repo-name">
                            {isTracked(r) ? (
                              <Link to={`${orgPath}/pulls${repoQuery(r)}`} title="Its pull requests">
                                {r.fullName}
                              </Link>
                            ) : (
                              r.fullName
                            )}
                            {r.htmlUrl && (
                              <a
                                className="external-link"
                                href={r.htmlUrl}
                                target="_blank"
                                rel="noreferrer"
                                aria-label={`${r.fullName} on GitHub`}
                                title="On GitHub"
                              >
                                <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
                                  <path
                                    d="M9 2.5h4.5V7M13.5 2.5 7 9M6 3.5H3.5v9h9V10"
                                    fill="none"
                                    stroke="currentColor"
                                    strokeWidth="1.4"
                                    strokeLinecap="round"
                                    strokeLinejoin="round"
                                  />
                                </svg>
                              </a>
                            )}
                          </span>
                        </th>
                        <td>
                          {isTracked(r) && r.itemsSyncedAt ? (
                            <span className="open-counts">
                              <Link to={`${orgPath}/issues${repoQuery(r)}`}>{r.openIssues ?? 0} issues</Link>
                              <Link to={`${orgPath}/pulls${repoQuery(r)}`}>{r.openPullRequests ?? 0} PRs</Link>
                            </span>
                          ) : (
                            <span className="muted">—</span>
                          )}
                          {isTracked(r) && r.itemsSyncError && (
                            <span className="status-detail status-detail-failed">{r.itemsSyncError}</span>
                          )}
                        </td>
                        <td>
                          <input
                            type="checkbox"
                            role="switch"
                            className="switch"
                            checked={isTracked(r)}
                            disabled={!canManage || id in pendingTracked}
                            aria-label={`Track the issues and pull requests of ${r.fullName}`}
                            title={canManage ? "Copy its issues and pull requests for the Issues and Pull requests pages" : "Admins only"}
                            onChange={(e) => void toggleTracked(r, e.target.checked)}
                          />
                        </td>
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
                            title={canManage ? undefined : "Admins only"}
                            onChange={(e) => void toggle(r, e.target.checked)}
                          />
                        </td>
                        <td>
                          <input
                            type="checkbox"
                            role="switch"
                            className="switch"
                            checked={auto}
                            disabled={!canManage || !!r.manual || !enabled || saving || id in pendingAuto}
                            aria-label={`Review pull requests in ${r.fullName} without being asked`}
                            title={autoWhy}
                            onChange={(e) => void toggleAuto(r, e.target.checked)}
                          />
                        </td>
                        <td>
                          <input
                            type="checkbox"
                            role="switch"
                            className="switch"
                            checked={hasIssues(r)}
                            disabled={!canManage || id in pendingIssues}
                            aria-label={`Track follow-ups in ${r.fullName} as issues there`}
                            title={canManage ? undefined : "Admins only"}
                            onChange={(e) => void toggleIssues(r, e.target.checked)}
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
                              <span className="chip">{auto ? "automatically" : "when asked"}</span>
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
