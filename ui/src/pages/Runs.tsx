import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api, type Run } from "../api";
import { errorMessage } from "../api/client";
import { useTableFilter } from "../components/filter";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { isActive, isDigest, isFollowUp, kindLabel, RUN_KINDS, RUN_STATUSES, runDuration, RunStatusBadge, shortDetail, shortSha, triggerLabel, useNow } from "../lib/runs";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

function ReviewForm({ org, orgPath, onCancel }: { org: string; orgPath: string; onCancel: () => void }) {
  const navigate = useNavigate();
  const repos = useLoad(`run-form-repositories:${org}`, () => api.listRepositories(org));
  const runners = useLoad(`run-form-runners:${org}`, () => api.listRunnersInfo(org));
  const [repositoryId, setRepositoryId] = useState("");
  // Runners the review is limited to. None means any runner.
  const [picked, setPicked] = useState<string[]>([]);
  const [number, setNumber] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const enabled = (repos.data ?? [])
    .filter((r) => r.enabled && r.id)
    .sort((a, b) => (a.fullName ?? "").localeCompare(b.fullName ?? ""));
  const selected = repositoryId || enabled[0]?.id || "";
  const runnerList = (runners.data?.runners ?? []).filter((r) => r.id && r.status !== "STATUS_PENDING");
  // A runner removed while the form was open is not asked for.
  const runnerIds = picked.filter((id) => runnerList.some((r) => r.id === id));
  const prNumber = Number(number);
  const valid = selected !== "" && Number.isInteger(prNumber) && prNumber > 0;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    try {
      const run = await api.createRun(org, selected, prNumber, runnerIds);
      if (!run.id) throw new Error("The server did not return the new run.");
      navigate(`${orgPath}/runs/${encodeURIComponent(run.id)}`);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form" onSubmit={submit} aria-label="Review a pull request">
      <h2>Review a pull request</h2>
      {error && <ErrorBanner message={error} />}
      {repos.error && <ErrorBanner message={repos.error} onRetry={() => void repos.reload()} />}
      {repos.loading ? (
        <Loading label="Loading repositories" />
      ) : enabled.length === 0 ? (
        !repos.error && (
          <p className="muted">
            No repository has reviews turned on. Turn them on under <Link to={`${orgPath}/repositories`}>Repositories</Link>{" "}
            first.
          </p>
        )
      ) : (
        <div className="form-row">
          <label className="field">
            <span className="field-label">Repository</span>
            <select value={selected} onChange={(e) => setRepositoryId(e.target.value)}>
              {enabled.map((r) => (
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
      )}
      {enabled.length > 0 && runnerList.length > 1 && (
        <fieldset className="field">
          <legend className="field-label">Runners</legend>
          <div className="choice-row">
            {runnerList.map((r) => (
              <label key={r.id} className="choice">
                <input
                  type="checkbox"
                  checked={picked.includes(r.id ?? "")}
                  onChange={(e) =>
                    setPicked((ids) => (e.target.checked ? [...ids, r.id ?? ""] : ids.filter((id) => id !== r.id)))
                  }
                />
                <span>
                  {r.name}
                  {r.status !== "STATUS_ONLINE" && <span className="muted"> (offline)</span>}
                </span>
              </label>
            ))}
          </div>
          <span className="field-hint">
            {runnerIds.length === 0 ? "None picked: any runner takes it." : "Only the picked runners take it."}
          </span>
        </fieldset>
      )}
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !valid}>
          {busy ? "Starting…" : "Start review"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** The runs of one pull request, newest first. */
type RunGroup = {
  key: string;
  repository: string;
  number: number | undefined;
  title: string | undefined;
  url: string | undefined;
  runs: Run[];
};

/**
 * A pull request with something to look at: a run that failed, is running or
 * is waiting for a runner. Its runs are shown without being asked for; the
 * others start out folded to one line.
 */
function needsAttention(g: RunGroup): boolean {
  return g.runs.some((r) => r.status === "STATUS_FAILED" || isActive(r.status));
}

/** How many runs of a pull request are shown before the rest is asked for. */
const GROUP_PREVIEW = 3;

export function Runs() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const orgPath = `/orgs/${encodeURIComponent(org.slug)}`;
  const runs = useLoad(`runs:${org.slug}`, () => api.listRuns(org.slug), 3000);
  // Keyed by org so the form does not follow the user to another organization.
  const [formOrg, setFormOrg] = useState<string>();
  const showForm = formOrg === org.slug;

  const list = runs.data ?? [];
  const filter = useTableFilter(list, {
    noun: "runs",
    text: (r) => [r.repository, `#${r.pullRequestNumber}`, r.pullRequestTitle, r.digestName, r.headSha, r.runnerName, r.statusDetail],
    facets: [
      {
        key: "status",
        label: "Status",
        options: RUN_STATUSES.map((s) => ({ ...s, test: (r) => r.status === s.value })),
      },
      {
        key: "kind",
        label: "Kind",
        options: RUN_KINDS.map((k) => ({ ...k, test: (r) => (r.kind ?? "KIND_REVIEW") === k.value })),
      },
    ],
  });
  // The list comes newest first, so a pull request sits where its latest run
  // is, and its runs stay newest first under it.
  const groups: RunGroup[] = [];
  const byKey = new Map<string, RunGroup>();
  for (const r of filter.rows) {
    // A digest's runs group under the digest, which has no pull request.
    const key = isDigest(r) ? `digest:${r.digestId ?? ""}` : `${r.repository ?? ""}#${r.pullRequestNumber ?? ""}`;
    let g = byKey.get(key);
    if (!g) {
      g = isDigest(r)
        ? { key, repository: `Digest: ${r.digestName || "deleted"}`, number: undefined, title: undefined, url: undefined, runs: [] }
        : { key, repository: r.repository ?? "", number: r.pullRequestNumber, title: r.pullRequestTitle, url: r.pullRequestUrl, runs: [] };
      byKey.set(key, g);
      groups.push(g);
    }
    g.runs.push(r);
  }
  // The pull requests whose older runs are shown too.
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(new Set());
  function toggle(key: string) {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  }
  // The pull requests opened or closed by hand. The others are open while
  // there is something to look at (see needsAttention), and all of them
  // while the table is narrowed by a filter or a search.
  const [opened, setOpened] = useState<ReadonlyMap<string, boolean>>(new Map());
  function setOpen(key: string, open: boolean) {
    setOpened((prev) => new Map(prev).set(key, open));
  }
  const [removeError, setRemoveError] = useState<string>();

  async function remove(id: string | undefined, label: string) {
    if (!id) return;
    setRemoveError(undefined);
    try {
      await api.deleteRun(org.slug, id);
      await runs.reload();
    } catch (err) {
      setRemoveError(`Could not remove the run for ${label}: ${errorMessage(err)}`);
    }
  }
  const now = useNow(list.some((r) => r.status === "STATUS_RUNNING"));

  const reviewButton = canManage && !showForm && (
    <button type="button" className="btn btn-primary" onClick={() => setFormOrg(org.slug)}>
      Review a pull request
    </button>
  );

  return (
    <>
      <PageHeader
        title="Runs"
        description="Reviews, answers to comments, and work on the reviewer's own pull requests, by pull request. The one with the latest run comes first."
        actions={list.length > 0 ? reviewButton : undefined}
      />

      {runs.error && <ErrorBanner message={runs.error} onRetry={() => void runs.reload()} />}
      {removeError && <ErrorBanner message={removeError} />}
      {showForm && <ReviewForm org={org.slug} orgPath={orgPath} onCancel={() => setFormOrg(undefined)} />}

      {runs.loading ? (
        <Loading label="Loading runs" />
      ) : list.length === 0 ? (
        !runs.error &&
        !showForm && (
          <div className="empty">
            <h2>No runs yet</h2>
            <p className="muted">
              Turn reviews on for a <Link to={`${orgPath}/repositories`}>repository</Link> and keep a{" "}
              <Link to={`${orgPath}/runners`}>runner</Link> online. Reviews start when a pull request is opened or updated.
            </p>
            {reviewButton}
          </div>
        )
      ) : (
        <>
          {filter.bar}
          {filter.rows.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap">
              <table className="grouped">
                <thead>
                  <tr>
                    <th scope="col">Status</th>
                    <th scope="col">Run</th>
                    <th scope="col">Trigger</th>
                    <th scope="col">Commit</th>
                    <th scope="col">Runner</th>
                    <th scope="col" className="num">
                      Findings
                    </th>
                    <th scope="col">Created</th>
                    <th scope="col" className="num">
                      Duration
                    </th>
                    {canManage && (
                      <th scope="col">
                        <span className="visually-hidden">Actions</span>
                      </th>
                    )}
                  </tr>
                </thead>
                {groups.map((g) => {
                  // What a filter or a search found is shown, not folded away.
                  const open = opened.get(g.key) ?? (filter.active || needsAttention(g));
                  const all = expanded.has(g.key);
                  const shown = !open ? [] : all ? g.runs : g.runs.slice(0, GROUP_PREVIEW);
                  const hidden = open ? g.runs.length - shown.length : 0;
                  const label = g.number === undefined ? g.repository : `${g.repository} #${g.number}`;
                  const latest = g.runs[0];
                  return (
                    <tbody key={g.key}>
                      <tr className="group-row">
                        <th scope="rowgroup" colSpan={canManage ? 9 : 8}>
                          <span className="group-head">
                            <button
                              type="button"
                              className="group-toggle"
                              aria-expanded={open}
                              aria-label={`${open ? "Hide" : "Show"} the runs of ${label}`}
                              onClick={() => setOpen(g.key, !open)}
                            >
                              <span className="group-chevron" aria-hidden="true" />
                              {label}
                            </button>
                            {g.title && (
                              <span className="group-title" title={g.title}>
                                {g.title}
                              </span>
                            )}
                            <span className="group-summary">
                              {!open && latest && (
                                <>
                                  <RunStatusBadge status={latest.status} />
                                  <span title={formatDateTime(latest.createdAt, "")}>{timeAgo(latest.createdAt, "")}</span>
                                </>
                              )}
                              <span>{g.runs.length === 1 ? "1 run" : `${g.runs.length} runs`}</span>
                              {g.url && (
                                <a href={g.url} target="_blank" rel="noreferrer">
                                  On GitHub
                                </a>
                              )}
                            </span>
                          </span>
                        </th>
                      </tr>
                      {shown.map((r) => {
                        const showDetail = r.statusDetail && (r.status === "STATUS_QUEUED" || r.status === "STATUS_FAILED");
                        return (
                          <tr key={r.id}>
                            <td>
                              <span className="status-cell">
                                <RunStatusBadge status={r.status} />
                                {showDetail && (
                                  <span
                                    className={`status-detail${r.status === "STATUS_FAILED" ? " status-detail-failed" : ""}`}
                                    title={r.statusDetail}
                                  >
                                    {shortDetail(r.statusDetail ?? "")}
                                  </span>
                                )}
                              </span>
                            </td>
                            <th scope="row">
                              <Link to={`${orgPath}/runs/${encodeURIComponent(r.id ?? "")}`}>{kindLabel(r)}</Link>
                            </th>
                            <td>{triggerLabel(r)}</td>
                            <td>{r.headSha ? <code title={r.headSha}>{shortSha(r.headSha)}</code> : <span className="muted">—</span>}</td>
                            <td>{r.runnerName || <span className="muted">—</span>}</td>
                            <td className="num">
                              {r.status === "STATUS_SUCCEEDED" && !isFollowUp(r) ? (r.findingCount ?? 0) : <span className="muted">—</span>}
                            </td>
                            <td title={formatDateTime(r.createdAt, "")}>{timeAgo(r.createdAt, "—")}</td>
                            <td className="num">
                              {runDuration(r, now) || <span className="muted">{isActive(r.status) ? "…" : "—"}</span>}
                            </td>
                            {canManage && (
                              <td className="row-actions">
                                <ConfirmButton
                                  label="Remove"
                                  confirmLabel={isActive(r.status) ? "Stop and remove" : "Remove"}
                                  onConfirm={() => remove(r.id, label)}
                                />
                              </td>
                            )}
                          </tr>
                        );
                      })}
                      {open && g.runs.length > GROUP_PREVIEW && (
                        <tr className="group-more">
                          <td colSpan={canManage ? 9 : 8}>
                            <button type="button" className="btn-link" aria-expanded={all} onClick={() => toggle(g.key)}>
                              {all ? "Show fewer runs" : hidden === 1 ? "Show 1 older run" : `Show ${hidden} older runs`}
                            </button>
                          </td>
                        </tr>
                      )}
                    </tbody>
                  );
                })}
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}
