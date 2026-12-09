import { useState } from "react";
import { Link } from "react-router-dom";
import { api, type OwnedPullRequest } from "../api";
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

function PhaseBadge({ phase }: { phase: OwnedPullRequest["phase"] }) {
  const p = (phase && PHASE[phase]) || { label: "Unknown", className: "badge-offline badge-plain" };
  return <span className={`badge ${p.className}`}>{p.label}</span>;
}

export function PullRequests() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const orgPath = `/orgs/${encodeURIComponent(org.slug)}`;
  const pulls = useLoad(`pull-requests:${org.slug}`, () => api.listOwnedPullRequests(org.slug), 5000);
  const [busy, setBusy] = useState<string>();
  const [actionError, setActionError] = useState<string>();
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

  async function release(p: OwnedPullRequest) {
    if (!p.id) return;
    setBusy(p.id);
    setActionError(undefined);
    try {
      await api.releaseOwnedPullRequest(org.slug, p.id);
      await pulls.reload();
    } catch (err) {
      setActionError(`Could not release ${p.repository} #${p.number}: ${errorMessage(err)}`);
    } finally {
      setBusy(undefined);
    }
  }

  return (
    <>
      <PageHeader
        title="Pull requests"
        description="Open pull requests the reviewer made and is still working on."
      />

      {actionError && <ErrorBanner message={actionError} />}
      {pulls.error && <ErrorBanner message={pulls.error} onRetry={() => void pulls.reload()} />}

      {pulls.loading ? (
        <Loading label="Loading pull requests" />
      ) : list.length === 0 ? (
        !pulls.error && (
          <div className="empty">
            <h2>No pull requests</h2>
            <p className="muted">
              Ask the reviewer in a comment, for example &ldquo;can you open a follow-up PR for this?&rdquo;.
            </p>
          </div>
        )
      ) : (
        <>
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
  );
}
