import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api, type FollowUp, type OwnedPullRequest } from "../api";
import { errorMessage } from "../api/client";
import { useTableFilter } from "../components/filter";
import { ErrorBanner, Loading, PageHeader } from "../components/ui";
import { shortSha } from "../lib/runs";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const PHASE: Record<string, { label: string; className: string }> = {
  PHASE_WORKING: { label: "Working", className: "badge-running" },
  PHASE_CHECKING: { label: "Waiting for checks", className: "badge-offline" },
  PHASE_READY: { label: "Ready to merge", className: "badge-online" },
  PHASE_STOPPED: { label: "Needs attention", className: "badge-failed" },
};

const STATE: Record<string, { label: string; className: string }> = {
  STATE_WAITING: { label: "Waiting for the merge", className: "badge-offline" },
  STATE_WORKING: { label: "Working", className: "badge-running" },
  STATE_FAILED: { label: "Needs attention", className: "badge-failed" },
};

function PhaseBadge({ phase }: { phase: OwnedPullRequest["phase"] }) {
  const p = (phase && PHASE[phase]) || { label: "Unknown", className: "badge-offline badge-plain" };
  return <span className={`badge ${p.className}`}>{p.label}</span>;
}

function StateBadge({ state }: { state: FollowUp["state"] }) {
  const s = (state && STATE[state]) || { label: "Unknown", className: "badge-offline badge-plain" };
  return <span className={`badge ${s.className}`}>{s.label}</span>;
}

/**
 * Adds a follow-up by hand: a pull request, and what to do once it merges. One on
 * a pull request merged already, or closed without being merged, is taken up now.
 */
function AddForm({ org, onAdded, onCancel }: { org: string; onAdded: () => Promise<void>; onCancel: () => void }) {
  const repos = useLoad(`follow-up-form-repositories:${org}`, () => api.listRepositories(org));
  const [repositoryId, setRepositoryId] = useState("");
  const [number, setNumber] = useState("");
  const [task, setTask] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const list = (repos.data ?? []).filter((r) => r.id).sort((a, b) => (a.fullName ?? "").localeCompare(b.fullName ?? ""));
  const selected = repositoryId || list[0]?.id || "";
  const prNumber = Number(number);
  const valid = selected !== "" && Number.isInteger(prNumber) && prNumber > 0 && task.trim() !== "";

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    try {
      await api.createFollowUp(org, selected, prNumber, task.trim());
      await onAdded();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form" onSubmit={submit} aria-label="Add a follow-up">
      <h2>Add a follow-up</h2>
      <p className="muted">
        Once the pull request is merged, the reviewer makes the change on the base branch, opens a pull request from it
        and works on that pull request until its checks pass. A pull request that is merged already is taken up now, and
        so is one closed without being merged: the change is made on its base branch and can bring over its work.
      </p>
      {error && <ErrorBanner message={error} />}
      {repos.error && <ErrorBanner message={repos.error} onRetry={() => void repos.reload()} />}
      {repos.loading ? (
        <Loading label="Loading repositories" />
      ) : (
        <>
          <div className="form-row">
            <label className="field">
              <span className="field-label">Repository</span>
              <select value={selected} onChange={(e) => setRepositoryId(e.target.value)}>
                {list.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.fullName}
                  </option>
                ))}
              </select>
            </label>
            <label className="field field-narrow">
              <span className="field-label">Pull request number</span>
              <input
                type="number"
                min={1}
                step={1}
                inputMode="numeric"
                value={number}
                onChange={(e) => setNumber(e.target.value)}
                placeholder="42"
                required
                autoFocus
              />
            </label>
          </div>
          <label className="field">
            <span className="field-label">What to do once it merges, or now if it is closed</span>
            <textarea
              rows={4}
              value={task}
              onChange={(e) => setTask(e.target.value)}
              placeholder="Open a follow-up pull request that takes up alice's comments on the validation."
              required
            />
            <span className="field-hint">
              The reviewer reads this together with the comments on the pull request, so you can point at them.
            </span>
          </label>
        </>
      )}
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !valid}>
          {busy ? "Adding…" : "Add"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

export function FollowUps() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const orgPath = `/orgs/${encodeURIComponent(org.slug)}`;
  const followUps = useLoad(`follow-ups:${org.slug}`, () => api.listFollowUps(org.slug), 5000);
  const pulls = useLoad(`pull-requests:${org.slug}`, () => api.listOwnedPullRequests(org.slug), 5000);
  const [adding, setAdding] = useState(false);
  const [busy, setBusy] = useState<string>();
  const [actionError, setActionError] = useState<string>();
  const waiting = followUps.data ?? [];
  const list = pulls.data ?? [];
  const filter = useTableFilter(list, {
    noun: "pull requests",
    text: (p) => [p.repository, `#${p.number}`, p.title, p.branch, p.baseBranch, p.requestedBy, p.phaseDetail],
    facets: [
      {
        key: "status",
        label: "Status",
        options: Object.entries(PHASE).map(([value, ph]) => ({ value, label: ph.label, test: (p) => p.phase === value })),
      },
    ],
  });

  async function act(id: string | undefined, what: string, run: () => Promise<unknown>, reload: () => Promise<unknown>) {
    if (!id) return;
    setBusy(id);
    setActionError(undefined);
    try {
      await run();
      await reload();
    } catch (err) {
      setActionError(`Could not ${what}: ${errorMessage(err)}`);
    } finally {
      setBusy(undefined);
    }
  }
  const release = (p: OwnedPullRequest) =>
    act(p.id, `release ${p.repository} #${p.number}`, () => api.releaseOwnedPullRequest(org.slug, p.id ?? ""), pulls.reload);
  const drop = (f: FollowUp) =>
    act(f.id, `drop the follow-up on ${f.repository} #${f.pullRequestNumber}`, () => api.dropFollowUp(org.slug, f.id ?? ""), followUps.reload);

  const loading = followUps.loading || pulls.loading;
  const empty = waiting.length === 0 && list.length === 0;

  return (
    <>
      <PageHeader
        title="Follow-ups"
        description="What the reviewer was asked to do once a pull request merges, and the pull requests it opened and still works on."
        actions={
          canManage && !adding ? (
            <button type="button" className="btn btn-primary" onClick={() => setAdding(true)}>
              Add
            </button>
          ) : undefined
        }
      />

      {adding && (
        <AddForm
          org={org.slug}
          onAdded={async () => {
            setAdding(false);
            await followUps.reload();
          }}
          onCancel={() => setAdding(false)}
        />
      )}
      {actionError && <ErrorBanner message={actionError} />}
      {followUps.error && <ErrorBanner message={followUps.error} onRetry={() => void followUps.reload()} />}
      {pulls.error && <ErrorBanner message={pulls.error} onRetry={() => void pulls.reload()} />}

      {loading ? (
        <Loading label="Loading follow-ups" />
      ) : empty ? (
        !followUps.error &&
        !pulls.error &&
        !adding && (
          <div className="empty">
            <h2>No follow-ups</h2>
            <p className="muted">
              Ask the reviewer in a comment, for example &ldquo;can you open a follow-up PR for this?&rdquo; or &ldquo;once this
              merges, open a follow-up PR that tightens the validation&rdquo;.
              {canManage ? " Or add one here, with a pull request and what to do once it merges." : ""}
            </p>
          </div>
        )
      ) : (
        <>
          {waiting.length > 0 && (
            <>
              <h3 className="section-title">Waiting for a merge</h3>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th scope="col">Status</th>
                      <th scope="col">Pull request</th>
                      <th scope="col">What to do</th>
                      <th scope="col">Asked by</th>
                      <th scope="col">Updated</th>
                      <th scope="col">
                        <span className="visually-hidden">Actions</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {waiting.map((f) => (
                      <tr key={f.id}>
                        <td>
                          <span className="status-cell">
                            <StateBadge state={f.state} />
                            {f.stateDetail && (
                              <span className={`status-detail${f.state === "STATE_FAILED" ? " status-detail-failed" : ""}`}>
                                {f.stateDetail}
                              </span>
                            )}
                          </span>
                        </td>
                        <th scope="row" className="wrap">
                          <a className="run-title" href={f.pullRequestUrl} target="_blank" rel="noreferrer">
                            <span>
                              {f.repository} #{f.pullRequestNumber}
                            </span>
                            {f.pullRequestTitle && (
                              <span className="run-title-text" title={f.pullRequestTitle}>
                                {f.pullRequestTitle}
                              </span>
                            )}
                          </a>
                        </th>
                        <td className="wrap">
                          <span className="status-cell">
                            <span className="status-detail" title={f.task}>
                              {f.task}
                            </span>
                            {f.issueNumber ? (
                              <a className="status-detail" href={f.issueUrl} target="_blank" rel="noreferrer">
                                Tracked in #{f.issueNumber}
                              </a>
                            ) : (
                              f.issueNote && (
                                <span className="status-detail" title="The repository has follow-up issues on">
                                  No issue: {f.issueNote}
                                </span>
                              )
                            )}
                          </span>
                        </td>
                        <td>{f.askedBy || <span className="muted">—</span>}</td>
                        <td title={formatDateTime(f.updatedAt, "")}>{timeAgo(f.updatedAt, "—")}</td>
                        <td>
                          <span className="row-actions">
                            {f.runId && <Link to={`${orgPath}/runs/${encodeURIComponent(f.runId)}`}>Run</Link>}
                            {!f.runId && f.askedRunId && (
                              <Link to={`${orgPath}/runs/${encodeURIComponent(f.askedRunId)}`}>Asked in</Link>
                            )}
                            {canManage && (
                              <button
                                type="button"
                                className="btn"
                                disabled={busy !== undefined}
                                title="Tell the reviewer not to do this. Nothing is posted on GitHub."
                                onClick={() => void drop(f)}
                              >
                                {busy === f.id ? "Dropping…" : "Drop"}
                              </button>
                            )}
                          </span>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}

          {list.length > 0 && (
            <>
              <h3 className="section-title">Pull requests the reviewer opened</h3>
              {filter.bar}
              {filter.rows.length === 0 ? (
                filter.none
              ) : (
                <div className="table-wrap">
                  <table>
                    <thead>
                      <tr>
                        <th scope="col">Status</th>
                        <th scope="col">Pull request</th>
                        <th scope="col">Asked for</th>
                        <th scope="col">Commit</th>
                        <th scope="col" className="num">
                          Attempts
                        </th>
                        <th scope="col">Updated</th>
                        <th scope="col">
                          <span className="visually-hidden">Actions</span>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {filter.rows.map((p) => (
                        <tr key={p.id}>
                          <td>
                            <span className="status-cell">
                              <PhaseBadge phase={p.phase} />
                              {p.phaseDetail && (
                                <span className={`status-detail${p.phase === "PHASE_STOPPED" ? " status-detail-failed" : ""}`}>
                                  {p.phaseDetail}
                                </span>
                              )}
                            </span>
                          </td>
                          <th scope="row" className="wrap">
                            <a className="run-title" href={p.url} target="_blank" rel="noreferrer">
                              <span>
                                {p.repository} #{p.number}
                              </span>
                              {p.title && (
                                <span className="run-title-text" title={p.title}>
                                  {p.title}
                                </span>
                              )}
                            </a>
                            <span className="muted">
                              <code>{p.branch}</code> into <code>{p.baseBranch}</code>
                            </span>
                          </th>
                          <td>
                            on #{p.sourcePullRequestNumber}
                            {p.requestedBy ? ` by ${p.requestedBy}` : ""}
                          </td>
                          <td>{p.headSha ? <code title={p.headSha}>{shortSha(p.headSha)}</code> : <span className="muted">—</span>}</td>
                          <td className="num">
                            {p.attempts ?? 0} of {p.maxAttempts ?? 0}
                          </td>
                          <td title={formatDateTime(p.updatedAt, "")}>{timeAgo(p.updatedAt, "—")}</td>
                          <td>
                            <span className="row-actions">
                              {p.lastRunId && <Link to={`${orgPath}/runs/${encodeURIComponent(p.lastRunId)}`}>Last run</Link>}
                              {canManage && (
                                <button
                                  type="button"
                                  className="btn"
                                  disabled={busy !== undefined}
                                  title="Stop looking after this pull request. It stays open on GitHub."
                                  onClick={() => void release(p)}
                                >
                                  {busy === p.id ? "Releasing…" : "Release"}
                                </button>
                              )}
                            </span>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </>
          )}
        </>
      )}
    </>
  );
}
