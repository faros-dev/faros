import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { api, type DigestMessageLine, type FindingSeverity, type Run, type RunFinding, type RunLogEntry } from "../api";
import { ApiError, errorMessage } from "../api/client";
import { ConfirmButton, ErrorBanner, Loading } from "../components/ui";
import { DIGEST_KIND_LABEL, isActive, isDigest, isFollowUp, kindLabel, runDuration, RunStatusBadge, shortSha, triggerLabel, useNow } from "../lib/runs";
import { formatDateTime } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const RUN_POLL_MS = 2000;
const LOG_POLL_MS = 1500;

const SEVERITY: Record<string, { label: string; className: string; rank: number }> = {
  SEVERITY_ERROR: { label: "Error", className: "finding-error", rank: 0 },
  SEVERITY_WARNING: { label: "Warning", className: "finding-warning", rank: 1 },
  SEVERITY_INFO: { label: "Info", className: "finding-info", rank: 2 },
};

function severity(s: FindingSeverity | undefined) {
  return (s && SEVERITY[s]) || { label: "Note", className: "finding-info", rank: 3 };
}

function sortFindings(findings: RunFinding[]): RunFinding[] {
  return [...findings].sort(
    (a, b) =>
      severity(a.severity).rank - severity(b.severity).rank ||
      (a.path ?? "").localeCompare(b.path ?? "") ||
      (a.startLine ?? 0) - (b.startLine ?? 0),
  );
}

function location(f: RunFinding): string {
  if (!f.path) return "General";
  if (!f.startLine) return f.path;
  return f.endLine && f.endLine > f.startLine ? `${f.path}:${f.startLine}-${f.endLine}` : `${f.path}:${f.startLine}`;
}

function Findings({ findings }: { findings: RunFinding[] }) {
  return (
    <div className="findings">
      {sortFindings(findings).map((f, i) => {
        const sev = severity(f.severity);
        return (
          <article key={i} className={`finding ${sev.className}`}>
            <div className="finding-head">
              <span className="finding-severity">{sev.label}</span>
              <span className="finding-path">{location(f)}</span>
            </div>
            <p className="prose">{f.body}</p>
            {f.suggestion && (
              <div className="finding-suggestion">
                <span className="field-label">Suggested change</span>
                <pre>
                  <code>{f.suggestion}</code>
                </pre>
              </div>
            )}
            {!f.inline && (
              <p className="muted">Not on a changed line, so it is in the review summary.</p>
            )}
          </article>
        );
      })}
    </div>
  );
}

/**
 * Loads a run's log incrementally: each poll asks only for entries after the
 * highest sequence number seen, and one last fetch follows the run finishing.
 */
function useRunLog(org: string, id: string, active: boolean | undefined) {
  const [entries, setEntries] = useState<RunLogEntry[]>([]);
  const [error, setError] = useState<string>();
  const lastSeq = useRef(0);
  const inFlight = useRef(false);

  useEffect(() => {
    // Until the run itself has loaded there is nothing to decide.
    if (active === undefined) return;
    let stopped = false;

    async function fetchMore() {
      if (inFlight.current) return;
      inFlight.current = true;
      try {
        const more = await api.listRunLog(org, id, lastSeq.current);
        if (stopped) return;
        setError(undefined);
        const fresh = more.filter((e) => Number(e.seq) > lastSeq.current);
        if (fresh.length > 0) {
          lastSeq.current = Math.max(...fresh.map((e) => Number(e.seq)));
          setEntries((prev) => [...prev, ...fresh]);
        }
      } catch (err) {
        if (!stopped) setError(errorMessage(err));
      } finally {
        inFlight.current = false;
      }
    }

    // Runs once on load and once more when the run turns terminal, which
    // picks up whatever was written after the last poll.
    void fetchMore();
    if (!active) return () => void (stopped = true);
    const timer = window.setInterval(() => {
      if (!document.hidden) void fetchMore();
    }, LOG_POLL_MS);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [org, id, active]);

  return { entries, error };
}

function RunLog({ entries, queued }: { entries: RunLogEntry[]; queued: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const pinned = useRef(true);

  // Follow new output only while the reader is at the bottom already.
  useLayoutEffect(() => {
    const el = box.current;
    if (el && pinned.current) el.scrollTop = el.scrollHeight;
  }, [entries.length]);

  return (
    <div
      ref={box}
      className="runlog"
      role="log"
      aria-label="Run log"
      tabIndex={0}
      onScroll={(e) => {
        const el = e.currentTarget;
        pinned.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
      }}
    >
      {entries.length === 0 ? (
        <div className="runlog-empty">{queued ? "Waiting for a runner…" : "No log output."}</div>
      ) : (
        entries.map((e) => {
          const kind = e.kind === "phase" || e.kind === "tool" || e.kind === "error" ? e.kind : "log";
          return (
            <div key={e.seq} className={`runlog-line runlog-${kind}`} title={formatDateTime(e.createdAt, "")}>
              {kind === "tool" ? `→ ${e.text ?? ""}` : e.text}
            </div>
          );
        })
      )}
    </div>
  );
}

/** The web page of the repository a line is about, from the line's own link. */
function repositoryUrl(line: DigestMessageLine): string | undefined {
  const m = line.url?.match(/^(https?:\/\/[^/]+\/[^/]+\/[^/]+)\//);
  return m?.[1];
}

/** A digest's message, grouped by repository, each line linking to its pull request or issue. */
function DigestLines({ lines, note }: { lines: DigestMessageLine[]; note: string | undefined }) {
  const groups = new Map<string, DigestMessageLine[]>();
  for (const l of lines) {
    const repo = l.repository ?? "";
    groups.set(repo, [...(groups.get(repo) ?? []), l]);
  }
  const ordered = [...groups.entries()].sort(([a], [b]) => a.toLowerCase().localeCompare(b.toLowerCase()));
  return (
    <>
      {ordered.map(([repo, items]) => {
        const home = repositoryUrl(items[0]);
        return (
          <section className="panel digest-group" key={repo} aria-label={repo}>
            <h3 className="digest-group-title">
              {home ? (
                <a href={home} target="_blank" rel="noreferrer">
                  {repo}
                </a>
              ) : (
                repo
              )}
              <span className="muted"> · {items.length === 1 ? "1 item" : `${items.length} items`}</span>
            </h3>
            <ul className="digest-lines">
              {items.map((l) => (
                <li key={l.key}>
                  <a href={l.url} target="_blank" rel="noreferrer" title={l.title}>
                    #{l.number}
                  </a>{" "}
                  <span className="chip">{DIGEST_KIND_LABEL[l.kind ?? ""] ?? l.kind}</span>
                  {l.repeat && <span className="chip">Still</span>} <span className="prose">{l.text}</span>
                </li>
              ))}
            </ul>
          </section>
        );
      })}
      {note && <p className="muted">{note}</p>}
    </>
  );
}

function Fact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}

function RunView({ id }: { id: string }) {
  const org = useOrg();
  const navigate = useNavigate();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const runsPath = `/orgs/${encodeURIComponent(org.slug)}/runs`;

  // Stops polling once the run can no longer change.
  const [settled, setSettled] = useState(false);
  const run = useLoad<Run | null>(
    `run:${org.slug}:${id}`,
    async () => {
      try {
        return await api.getRun(org.slug, id);
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) return null;
        throw err;
      }
    },
    settled ? undefined : RUN_POLL_MS,
  );
  const data = run.data;
  const active = data ? isActive(data.status) : undefined;
  useEffect(() => {
    if (data === null || active === false) setSettled(true);
  }, [data, active]);

  const log = useRunLog(org.slug, id, data ? active : undefined);
  const now = useNow(data?.status === "STATUS_RUNNING");
  const [busy, setBusy] = useState<"cancel" | "retry">();
  const [actionError, setActionError] = useState<string>();

  async function cancel() {
    setBusy("cancel");
    setActionError(undefined);
    try {
      await api.cancelRun(org.slug, id);
      await run.reload();
    } catch (err) {
      setActionError(`Could not cancel the run: ${errorMessage(err)}`);
    } finally {
      setBusy(undefined);
    }
  }

  async function retry() {
    setBusy("retry");
    setActionError(undefined);
    try {
      const next = await api.retryRun(org.slug, id);
      if (!next.id) throw new Error("The server did not return the new run.");
      navigate(`${runsPath}/${encodeURIComponent(next.id)}`);
    } catch (err) {
      setActionError(`Could not rerun: ${errorMessage(err)}`);
      setBusy(undefined);
    }
  }

  async function remove() {
    setActionError(undefined);
    try {
      await api.deleteRun(org.slug, id);
      navigate(runsPath);
    } catch (err) {
      setActionError(`Could not remove the run: ${errorMessage(err)}`);
    }
  }

  if (run.loading) return <Loading label="Loading run" />;
  if (data === null) {
    return (
      <div className="empty">
        <h1>Run not found</h1>
        <p className="muted">This run does not exist or belongs to another organization.</p>
        <Link className="btn" to={runsPath}>
          Back to runs
        </Link>
      </div>
    );
  }
  if (!data) {
    return <ErrorBanner message={run.error ?? "Could not load the run."} onRetry={() => void run.reload()} />;
  }

  const digest = isDigest(data);
  const title = digest ? `Digest: ${data.digestName || "deleted"}` : `${data.repository ?? ""} #${data.pullRequestNumber ?? ""}`;
  const digestsPath = `/orgs/${encodeURIComponent(org.slug)}/digests`;
  const duration = runDuration(data, now);
  const findings = data.findings ?? [];
  const followUp = isFollowUp(data);
  // A review can always be run again. A follow-up or a digest only when it
  // ended without its answer, and work on the reviewer's own pull request
  // never: the server refuses the rest.
  const unanswered = data.status === "STATUS_FAILED" || data.status === "STATUS_CANCELLED";
  const canRerun = !active && (digest ? unanswered : !followUp || (data.kind === "KIND_FOLLOW_UP" && unanswered));
  // A follow-up that succeeded without posting says why: nothing was asked of the reviewer.
  const showDetail =
    data.statusDetail &&
    (data.status === "STATUS_QUEUED" || data.status === "STATUS_FAILED" || ((followUp || digest) && data.status === "STATUS_SUCCEEDED"));

  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumb">
        <Link to={runsPath}>Runs</Link>
        <span aria-hidden="true">/</span>
        <span>{title}</span>
      </nav>
      <header className="page-header">
        <div>
          <h1>
            {digest && data.digestId ? (
              <Link to={digestsPath}>{title}</Link>
            ) : data.pullRequestUrl ? (
              <a href={data.pullRequestUrl} target="_blank" rel="noreferrer">
                {title}
              </a>
            ) : (
              title
            )}
          </h1>
          {!digest && data.pullRequestTitle && <p className="muted">{data.pullRequestTitle}</p>}
        </div>
        <div className="page-actions">
          {data.reviewUrl && (
            <a className="btn" href={data.reviewUrl} target="_blank" rel="noreferrer">
              {followUp ? "View reply on GitHub" : "View review on GitHub"}
            </a>
          )}
          {canManage && active && (
            <button type="button" className="btn" disabled={busy !== undefined} onClick={() => void cancel()}>
              {busy === "cancel" ? "Cancelling…" : "Cancel"}
            </button>
          )}
          {canManage && canRerun && (
            <button type="button" className="btn" disabled={busy !== undefined} onClick={() => void retry()}>
              {busy === "retry" ? "Starting…" : "Rerun"}
            </button>
          )}
          {canManage && (
            <ConfirmButton
              label="Remove"
              confirmLabel={
                active ? "Stop and remove" : "Remove (stays on GitHub)"
              }
              onConfirm={remove}
              disabled={busy !== undefined}
            />
          )}
        </div>
      </header>

      {actionError && <ErrorBanner message={actionError} />}
      {run.error && <ErrorBanner message={run.error} onRetry={() => void run.reload()} />}

      <section className="panel" aria-label="Run details">
        <div className="run-status-line" role="status">
          <RunStatusBadge status={data.status} />
          {showDetail && (
            <span className={`status-detail${data.status === "STATUS_FAILED" ? " status-detail-failed" : ""}`}>
              {data.statusDetail}
            </span>
          )}
        </div>
        <dl className="facts">
          {!digest && <Fact label="Commit">{data.headSha ? <code title={data.headSha}>{shortSha(data.headSha)}</code> : "—"}</Fact>}
          <Fact label="Kind">{kindLabel(data)}</Fact>
          <Fact label="Trigger">{triggerLabel(data)}</Fact>
          <Fact label="Runner">{data.runnerName || "—"}</Fact>
          <Fact label="Harness">{data.harness || "—"}</Fact>
          <Fact label="Rule">{data.ruleName || "Built-in"}</Fact>
          <Fact label="Prompt">
            {data.promptName
              ? `${data.promptName}${data.promptVersion ? ` v${data.promptVersion}` : ""}`
              : "Built-in instructions"}
          </Fact>
          {(data.skillNames ?? []).length > 0 && (
            <Fact label="Skills">
              <span className="chips">
                {(data.skillNames ?? []).map((name) => (
                  <span key={name} className="chip">
                    {name}
                  </span>
                ))}
              </span>
            </Fact>
          )}
          {(data.runnerLabels ?? []).length > 0 && (
            <Fact label="Runner labels">
              <span className="chips">
                {(data.runnerLabels ?? []).map((label) => (
                  <span key={label} className="chip">
                    {label}
                  </span>
                ))}
              </span>
            </Fact>
          )}
          {(data.pickedRunnerNames ?? []).length > 0 && (
            <Fact label="Picked runners">{(data.pickedRunnerNames ?? []).join(", ")}</Fact>
          )}
          <Fact label="Model">{data.modelCredentialName || "Runner's own login"}</Fact>
          <Fact label="Created">{formatDateTime(data.createdAt)}</Fact>
          <Fact label="Started">{formatDateTime(data.startedAt)}</Fact>
          <Fact label="Finished">{formatDateTime(data.finishedAt)}</Fact>
          <Fact label="Duration">{duration || "—"}</Fact>
        </dl>
      </section>

      {digest && (data.digestMessage?.lines ?? []).length > 0 ? (
        <>
          <h2 className="section-title">Message</h2>
          <DigestLines lines={data.digestMessage?.lines ?? []} note={data.digestMessage?.note} />
        </>
      ) : (
        data.summary && (
          <>
            <h2 className="section-title">{digest ? "Message" : followUp ? "Reply" : "Summary"}</h2>
            <section className="panel" aria-label={digest ? "Message" : followUp ? "Reply" : "Summary"}>
              <p className="prose">{data.summary}</p>
            </section>
          </>
        )
      )}

      {findings.length > 0 && (
        <>
          <h2 className="section-title">
            {findings.length} {findings.length === 1 ? "finding" : "findings"}
          </h2>
          <Findings findings={findings} />
        </>
      )}
      {data.status === "STATUS_SUCCEEDED" && findings.length === 0 && !followUp && !digest && (
        <p className="empty-inline">No findings.</p>
      )}

      <h2 className="section-title">Log</h2>
      {log.error && <ErrorBanner message={`Could not load the log: ${log.error}`} />}
      <RunLog entries={log.entries} queued={data.status === "STATUS_QUEUED"} />
    </>
  );
}

/** Keyed by run so that following a retry to the new run starts from a clean state. */
export function RunDetail() {
  const { id = "" } = useParams();
  return <RunView key={id} id={id} />;
}
