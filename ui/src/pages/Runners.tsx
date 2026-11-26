import { useState, type FormEvent } from "react";
import { api, type CreateRunnerResponse, type Runner, type RunnerStatus } from "../api";
import { errorMessage } from "../api/client";
import { ConfirmButton, CopyBlock, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { formatDateTime, parseTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const STATUS: Record<string, { label: string; className: string }> = {
  STATUS_PENDING: { label: "Pending", className: "badge-pending" },
  STATUS_ONLINE: { label: "Online", className: "badge-online" },
  STATUS_OFFLINE: { label: "Offline", className: "badge-offline" },
};

function StatusBadge({ status }: { status: RunnerStatus | undefined }) {
  const s = (status && STATUS[status]) || { label: "Unknown", className: "badge-offline" };
  return <span className={`badge ${s.className}`}>{s.label}</span>;
}

function Chips({ values }: { values: string[] | undefined }) {
  if (!values?.length) return <span className="muted">—</span>;
  return (
    <span className="chips">
      {values.map((v) => (
        <span key={v} className="chip">
          {v}
        </span>
      ))}
    </span>
  );
}

export interface Reveal {
  runnerId: string;
  runnerName: string;
  token: string;
  startCommand: string;
  serviceInstallCommand: string;
  agentInstallCommand: string;
}

export function toReveal(res: CreateRunnerResponse): Reveal {
  return {
    runnerId: res.runner?.id ?? "",
    runnerName: res.runner?.name ?? "",
    token: res.registrationToken ?? "",
    startCommand: res.startCommand ?? "",
    serviceInstallCommand: res.serviceInstallCommand ?? "",
    agentInstallCommand: res.agentInstallCommand ?? "",
  };
}

export function TokenReveal({ reveal, runner, onDismiss }: { reveal: Reveal; runner: Runner | undefined; onDismiss: () => void }) {
  const registered = runner && runner.status !== "STATUS_PENDING";
  const expires = parseTime(runner?.registrationExpiresAt);
  return (
    <section className="panel reveal" aria-label={`Registration token for ${reveal.runnerName}`}>
      <div className="reveal-head">
        <h2>
          Start runner <code>{reveal.runnerName}</code>
        </h2>
        <button type="button" className="btn btn-small" onClick={onDismiss}>
          Dismiss
        </button>
      </div>
      {registered ? (
        <p className="banner banner-ok" role="status">
          The runner registered{runner.hostname ? ` from ${runner.hostname}` : ""} and is{" "}
          {runner.status === "STATUS_ONLINE" ? "online" : "currently offline"}. The token below is now spent.
        </p>
      ) : (
        <>
          <p className="banner banner-warn">
            This token is shown only once. Copy it now; it cannot be displayed again. It works for a single registration
            {expires ? ` and expires ${timeAgo(runner?.registrationExpiresAt)}` : ""}.
          </p>
          <p className="muted">
            Run this on the machine that has your coding harness installed. The runner dials out to this server, so it
            needs no open ports.
          </p>
        </>
      )}
      {reveal.serviceInstallCommand && (
        <>
          <CopyBlock label="Install as a service (macOS, Linux)" value={reveal.serviceInstallCommand} />
          <p className="muted">
            Registers the runner and keeps it running in the background for your user, with no terminal open and no
            root. <code>reagent runner uninstall</code> removes it.
          </p>
        </>
      )}
      {reveal.startCommand && (
        <CopyBlock
          label={reveal.serviceInstallCommand ? "Or run it in this terminal" : "Start command"}
          value={reveal.startCommand}
        />
      )}
      {reveal.agentInstallCommand && (
        <>
          <p className="muted">
            Or install it in a Kubernetes cluster instead. As a cluster agent it runs each review in a pod of its own,
            which needs a model credential (or a Secret with the model key in that cluster), since a pod has no login
            of its own.
          </p>
          <CopyBlock label="Install as a cluster agent" value={reveal.agentInstallCommand} />
        </>
      )}
      <CopyBlock label="Registration token" value={reveal.token} />
      {!registered && (
        <p className="loading" role="status">
          <span className="spinner" aria-hidden="true" />
          {runner ? "Waiting for the runner to connect…" : "Waiting for the runner list…"}
        </p>
      )}
    </section>
  );
}

/** Creates a runner, or edits the one given. */
function RunnerForm({
  org,
  runner,
  onCreated,
  onSaved,
  onCancel,
}: {
  org: string;
  runner?: Runner;
  onCreated: (res: CreateRunnerResponse) => void;
  onSaved: () => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(runner?.name ?? "");
  const [labels, setLabels] = useState((runner?.labels ?? []).join(", "));
  const [maxParallel, setMaxParallel] = useState(runner?.maxParallel ?? 1);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      const parsed = [...new Set(labels.split(",").map((l) => l.trim()).filter(Boolean))];
      const body = { name: name.trim(), labels: parsed, maxParallel };
      if (runner?.id) {
        await api.updateRunner(org, runner.id, body);
        onSaved();
      } else {
        onCreated(await api.createRunner(org, body));
      }
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form" onSubmit={submit} aria-label={runner ? `Edit runner ${runner.name}` : "Create runner"}>
      <h2>{runner ? `Edit ${runner.name}` : "Create runner"}</h2>
      {runner && (
        <p className="muted">
          Changes apply to the next review that is dispatched. Reviews already running are not touched, and the runner
          does not need a restart.
        </p>
      )}
      {error && <ErrorBanner message={error} />}
      <label className="field">
        <span className="field-label">Name</span>
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="my-laptop" required autoFocus spellCheck={false} />
      </label>
      <label className="field">
        <span className="field-label">Labels</span>
        <input value={labels} onChange={(e) => setLabels(e.target.value)} placeholder="linux, gpu" spellCheck={false} />
        <span className="field-hint">Optional, comma-separated. Rules can target runners by label.</span>
      </label>
      <label className="field field-narrow">
        <span className="field-label">Max parallel runs</span>
        <input
          type="number"
          min={1}
          max={64}
          value={maxParallel}
          onChange={(e) => setMaxParallel(Math.max(1, Number(e.target.value) || 1))}
          required
        />
        <span className="field-hint">1 reviews one pull request at a time and queues the rest.</span>
      </label>
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !name.trim()}>
          {runner ? (busy ? "Saving…" : "Save") : busy ? "Creating…" : "Create runner"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

export function Runners() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const runners = useLoad(`runners:${org.slug}`, () => api.listRunners(org.slug), 3000);

  // Keyed by org so a token is never shown under a different organization.
  const [creating, setCreating] = useState<string>();
  const [editState, setEditState] = useState<{ org: string; id: string }>();
  const [revealState, setRevealState] = useState<{ org: string; reveal: Reveal }>();
  const [actionError, setActionError] = useState<string>();
  const [busyId, setBusyId] = useState<string>();

  const reveal = revealState?.org === org.slug ? revealState.reveal : undefined;
  const list = runners.data ?? [];
  const editingRunner = editState?.org === org.slug ? list.find((r) => r.id === editState.id) : undefined;
  const showForm = creating === org.slug && !editingRunner;

  function showToken(res: CreateRunnerResponse) {
    setRevealState({ org: org.slug, reveal: toReveal(res) });
    setCreating(undefined);
    void runners.reload();
  }

  async function regenerate(r: Runner) {
    if (!r.id) return;
    setBusyId(r.id);
    setActionError(undefined);
    try {
      showToken(await api.regenerateRunnerToken(org.slug, r.id));
    } catch (err) {
      setActionError(`Could not regenerate the token for ${r.name}: ${errorMessage(err)}`);
    } finally {
      setBusyId(undefined);
    }
  }

  async function remove(r: Runner) {
    if (!r.id) return;
    setActionError(undefined);
    try {
      await api.deleteRunner(org.slug, r.id);
      if (reveal?.runnerId === r.id) setRevealState(undefined);
      await runners.reload();
    } catch (err) {
      setActionError(`Could not delete ${r.name}: ${errorMessage(err)}`);
    }
  }

  const createButton = canManage && !showForm && !editingRunner && (
    <button type="button" className="btn btn-primary" onClick={() => setCreating(org.slug)}>
      Create runner
    </button>
  );

  return (
    <>
      <PageHeader
        title="Runners"
        description="Machines that check out a pull request and run your coding harness on it."
        actions={list.length > 0 ? createButton : undefined}
      />

      {actionError && <ErrorBanner message={actionError} />}
      {runners.error && <ErrorBanner message={runners.error} onRetry={() => void runners.reload()} />}

      {showForm && (
        <RunnerForm org={org.slug} onCreated={showToken} onSaved={() => undefined} onCancel={() => setCreating(undefined)} />
      )}
      {editingRunner && (
        <RunnerForm
          key={editingRunner.id}
          org={org.slug}
          runner={editingRunner}
          onCreated={() => undefined}
          onSaved={() => {
            setEditState(undefined);
            void runners.reload();
          }}
          onCancel={() => setEditState(undefined)}
        />
      )}

      {reveal && (
        <TokenReveal
          reveal={reveal}
          runner={list.find((r) => r.id === reveal.runnerId)}
          onDismiss={() => setRevealState(undefined)}
        />
      )}

      {runners.loading ? (
        <Loading label="Loading runners" />
      ) : list.length === 0 && !runners.error ? (
        !showForm &&
        !reveal && (
          <div className="empty">
            <h2>No runners yet</h2>
            <p className="muted">
              A runner is a small process on a laptop, workstation or VM you control. It dials out to reagent, waits for
              review jobs, checks out the pull request and runs the coding harness already installed there, with your
              own model credentials. Nothing is reviewed until at least one runner is online.
            </p>
            {canManage ? createButton : <p className="muted">Ask an organization admin to create one.</p>}
          </div>
        )
      ) : (
        list.length > 0 && (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Status</th>
                  <th scope="col">Hostname</th>
                  <th scope="col">Harnesses</th>
                  <th scope="col">Labels</th>
                  <th scope="col" className="num">
                    Max parallel
                  </th>
                  <th scope="col">Last seen</th>
                  <th scope="col">Version</th>
                  {canManage && (
                    <th scope="col">
                      <span className="visually-hidden">Actions</span>
                    </th>
                  )}
                </tr>
              </thead>
              <tbody>
                {list.map((r) => (
                  <tr key={r.id}>
                    <th scope="row">{r.name}</th>
                    <td>
                      <StatusBadge status={r.status} />
                    </td>
                    <td>{r.hostname || <span className="muted">—</span>}</td>
                    <td>
                      <Chips values={r.harnesses} />
                    </td>
                    <td>
                      <Chips values={r.labels} />
                    </td>
                    <td className="num">{r.maxParallel ?? 1}</td>
                    <td title={formatDateTime(r.lastSeenAt, "")}>
                      {r.status === "STATUS_ONLINE" ? "now" : timeAgo(r.lastSeenAt)}
                    </td>
                    <td>{r.version ? <code>{r.version}</code> : <span className="muted">—</span>}</td>
                    {canManage && (
                      <td className="row-actions">
                        {r.status === "STATUS_PENDING" && (
                          <button type="button" className="btn btn-small" disabled={busyId === r.id} onClick={() => void regenerate(r)}>
                            {busyId === r.id ? "Working…" : "Regenerate token"}
                          </button>
                        )}
                        <button
                          type="button"
                          className="btn btn-small"
                          onClick={() => {
                            setCreating(undefined);
                            setEditState({ org: org.slug, id: r.id ?? "" });
                          }}
                        >
                          Edit
                        </button>
                        <ConfirmButton label="Delete" confirmLabel={`Delete ${r.name}`} onConfirm={() => remove(r)} />
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )
      )}
    </>
  );
}
