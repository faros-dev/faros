import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api } from "../api";
import { errorMessage } from "../api/client";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { isActive, isFollowUp, kindLabel, runDuration, RunStatusBadge, shortSha, triggerLabel, useNow } from "../lib/runs";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

function ReviewForm({ org, orgPath, onCancel }: { org: string; orgPath: string; onCancel: () => void }) {
  const navigate = useNavigate();
  const repos = useLoad(`run-form-repositories:${org}`, () => api.listRepositories(org));
  const [repositoryId, setRepositoryId] = useState("");
  const [number, setNumber] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const enabled = (repos.data ?? [])
    .filter((r) => r.enabled && r.id)
    .sort((a, b) => (a.fullName ?? "").localeCompare(b.fullName ?? ""));
  const selected = repositoryId || enabled[0]?.id || "";
  const prNumber = Number(number);
  const valid = selected !== "" && Number.isInteger(prNumber) && prNumber > 0;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    try {
      const run = await api.createRun(org, selected, prNumber);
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

export function Runs() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const orgPath = `/orgs/${encodeURIComponent(org.slug)}`;
  const runs = useLoad(`runs:${org.slug}`, () => api.listRuns(org.slug), 3000);
  // Keyed by org so the form does not follow the user to another organization.
  const [formOrg, setFormOrg] = useState<string>();
  const showForm = formOrg === org.slug;

  const list = runs.data ?? [];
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
        description="Each run is one review of one pull request at one commit, the reviewer's answer to something said to it, or its work on a pull request it opened."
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
              A review starts when a pull request is opened or updated in a connected repository that has reviews turned
              on under <Link to={`${orgPath}/repositories`}>Repositories</Link>. A runner must be online to take it; see{" "}
              <Link to={`${orgPath}/runners`}>Runners</Link>.
            </p>
            {reviewButton}
          </div>
        )
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Status</th>
                <th scope="col">Pull request</th>
                <th scope="col">Commit</th>
                <th scope="col">Trigger</th>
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
            <tbody>
              {list.map((r) => {
                const showDetail = r.statusDetail && (r.status === "STATUS_QUEUED" || r.status === "STATUS_FAILED");
                return (
                  <tr key={r.id}>
                    <td>
                      <span className="status-cell">
                        <RunStatusBadge status={r.status} />
                        {showDetail && (
                          <span className={`status-detail${r.status === "STATUS_FAILED" ? " status-detail-failed" : ""}`}>
                            {r.statusDetail}
                          </span>
                        )}
                      </span>
                    </td>
                    <th scope="row">
                      <Link className="run-title" to={`${orgPath}/runs/${encodeURIComponent(r.id ?? "")}`}>
                        <span>
                          {r.repository} #{r.pullRequestNumber}
                        </span>
                        {r.pullRequestTitle && (
                          <span className="run-title-text" title={r.pullRequestTitle}>
                            {r.pullRequestTitle}
                          </span>
                        )}
                      </Link>
                    </th>
                    <td>{r.headSha ? <code title={r.headSha}>{shortSha(r.headSha)}</code> : <span className="muted">—</span>}</td>
                    <td>
                      {triggerLabel(r)}
                      {isFollowUp(r) && <span className="muted"> · {kindLabel(r)}</span>}
                    </td>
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
                          onConfirm={() => remove(r.id, `${r.repository} #${r.pullRequestNumber}`)}
                        />
                      </td>
                    )}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}
