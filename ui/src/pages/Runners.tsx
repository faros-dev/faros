import { useRef, useState, type FormEvent } from "react";
import { api, type CreateRunnerResponse, type ModelCredential, type Runner, type RunnerStatus } from "../api";
import { errorMessage } from "../api/client";
import { useTableFilter } from "../components/filter";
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

/** How to move runners to the server's version, on the machines they run on. */
function Upgrade({ serverVersion, command, names }: { serverVersion: string; command: string; names: string[] }) {
  return (
    <>
      <p>
        {names.join(", ")} {names.length === 1 ? "is" : "are"} older than this server (<code>{serverVersion}</code>).
        Reviews still work, newer settings may not. Run this on the runner's machine.
      </p>
      {command ? (
        <CopyBlock label="Upgrade (macOS, Linux)" value={command} />
      ) : (
        <p>
          Install reagent {serverVersion} there, then run <code>reagent runner restart</code>.
        </p>
      )}
      <dl className="help-list">
        <dt>Installed as a service</dt>
        <dd>
          Nothing else to do. The runner keeps its registration. A review running at that moment is cut off.
        </dd>
        <dt>Started by hand with reagent runner start</dt>
        <dd>
          Stop the runner and start it again with the new binary.
        </dd>
        <dt>Installed as a cluster agent</dt>
        <dd>
          Upgrade the chart:{" "}
          <code>helm upgrade reagent-agent oci://ghcr.io/railgrid/charts/reagent-agent -n reagent-agent --reuse-values</code>
        </dd>
      </dl>
    </>
  );
}

export interface Reveal {
  runnerId: string;
  runnerName: string;
  token: string;
  startCommand: string;
  serviceInstallCommand: string;
  agentInstallCommand: string;
  /** Installs the reagent binary from this server; empty when the server has none to hand out. */
  installCommand: string;
}

export function toReveal(res: CreateRunnerResponse): Reveal {
  return {
    runnerId: res.runner?.id ?? "",
    runnerName: res.runner?.name ?? "",
    token: res.registrationToken ?? "",
    startCommand: res.startCommand ?? "",
    serviceInstallCommand: res.serviceInstallCommand ?? "",
    agentInstallCommand: res.agentInstallCommand ?? "",
    installCommand: res.installCommand ?? "",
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
          {runner.status === "STATUS_ONLINE" ? "online" : "offline"}. The token is spent.
        </p>
      ) : (
        <>
          <p className="banner banner-warn">
            Copy the token now: it is shown once and works for one registration
            {expires ? `, and expires ${timeAgo(runner?.registrationExpiresAt)}` : ""}.
          </p>
          <p className="muted">
            Run this on the machine with your coding harness. No open ports needed.
          </p>
        </>
      )}
      {reveal.installCommand && (
        <>
          <CopyBlock label="1. Get reagent on that machine (macOS, Linux)" value={reveal.installCommand} />
          <p className="muted">
            Installs <code>reagent</code> into <code>~/.local/bin</code>. Skip if it is already there.
          </p>
        </>
      )}
      {reveal.serviceInstallCommand && (
        <>
          <CopyBlock label={reveal.installCommand ? "2. Install the runner as a service" : "Install as a service (macOS, Linux)"} value={reveal.serviceInstallCommand} />
          <p className="muted">
            Runs in the background for your user, without root. <code>reagent runner uninstall</code> removes it.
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
            Or run it in Kubernetes, one pod per review. That needs a model credential, or a Secret with the model
            key in the cluster.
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

// The service names below are the ones `reagent runner install` uses
// (pkg/runner/install.go).
const LAUNCHD_SERVICE = "gui/$(id -u)/ai.railgrid.reagent.runner";
const SYSTEMD_UNIT = "reagent-runner.service";

/** How to find out why a runner is offline, on the machine it runs on. */
function Troubleshooting() {
  return (
    <>
      <p>
        <strong>Offline</strong> means the runner is not connected. Look on its machine (see <em>Hostname</em>).
      </p>
      <CopyBlock label="On that machine" value="reagent runner status" />
      <p className="muted">
        Shows the registration, the service, the end of the log and what to do. It changes nothing.
      </p>

      <details className="help-group">
        <summary>Installed as a service on macOS</summary>
        <CopyBlock label="Is it running?" value={`launchctl print ${LAUNCHD_SERVICE} | grep -E "state =|pid =|last exit"`} />
        <p className="muted">
          <code>state = running</code> with a <code>pid</code> is alive. An error means it is not loaded: run{" "}
          <code>reagent runner install</code> again, on the Mac itself and not over SSH. No token needed.
        </p>
        <CopyBlock label="Read its log" value="tail -n 50 ~/Library/Logs/reagent-runner.log" />
        <CopyBlock label="Restart it" value={`launchctl kickstart -k ${LAUNCHD_SERVICE}`} />
        <p className="muted">Runs only while you are logged in and the Mac is awake.</p>
      </details>

      <details className="help-group">
        <summary>Installed as a service on Linux</summary>
        <CopyBlock label="Is it running?" value={`systemctl --user status ${SYSTEMD_UNIT}`} />
        <CopyBlock label="Read its log" value={`journalctl --user -u ${SYSTEMD_UNIT} -n 50`} />
        <CopyBlock label="Restart it" value={`systemctl --user restart ${SYSTEMD_UNIT}`} />
        <p className="muted">
          Stops when you log out? Run <code>sudo loginctl enable-linger $USER</code>.
        </p>
      </details>

      <details className="help-group">
        <summary>Started in a terminal, or as a cluster agent</summary>
        <p className="muted">
          <code>reagent runner start</code> logs to its terminal and stops when the terminal closes. A cluster agent
          logs in its pod:
        </p>
        <CopyBlock label="Cluster agent" value={"kubectl -n reagent-agent get pods\nkubectl -n reagent-agent logs POD --tail=50"} />
      </details>

      <details className="help-group">
        <summary>What the log is telling you</summary>
        <dl className="help-list">
          <dt>
            <code>connected</code> is the last line, yet the runner is Offline here
          </dt>
          <dd>The connection died without the runner noticing. Restart it.</dd>
          <dt>
            <code>connected</code> and <code>tunnel closed</code> take turns every second
          </dt>
          <dd>
            Two processes share one registration, usually <code>reagent runner start</code> in a terminal next to the
            service. Find them with <code>pgrep -fl "reagent runner"</code> and stop one.
          </dd>
          <dt>
            <code>disconnected, retrying</code> with <code>no such host</code>, <code>connection refused</code> or a
            timeout
          </dt>
          <dd>The machine cannot reach this server. The runner retries by itself.</dd>
          <dt>
            <code>the server no longer accepts this runner's credential</code>
          </dt>
          <dd>
            The runner was deleted here. Create a new one and install it again.
          </dd>
          <dt>The runner is Online but reviews fail to start</dt>
          <dd>
            The service found no harness. Run <code>reagent runner install</code> again from a shell where{" "}
            <code>claude</code> works. Each failed run says why.
          </dd>
        </dl>
      </details>
    </>
  );
}

/** Creates a runner, or edits the one given. */
function RunnerForm({
  org,
  runner,
  credentials,
  onCreated,
  onSaved,
  onCancel,
}: {
  org: string;
  runner?: Runner;
  credentials: ModelCredential[];
  onCreated: (res: CreateRunnerResponse) => void;
  onSaved: () => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(runner?.name ?? "");
  const [labels, setLabels] = useState((runner?.labels ?? []).join(", "));
  const [maxParallel, setMaxParallel] = useState(runner?.maxParallel ?? 1);
  const [deepDive, setDeepDive] = useState(runner?.deepDive ?? false);
  const [credentialId, setCredentialId] = useState(runner?.modelCredentialId ?? "");
  const defaultCredential = credentials.find((c) => c.isDefault);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      const parsed = [...new Set(labels.split(",").map((l) => l.trim()).filter(Boolean))];
      const body = { name: name.trim(), labels: parsed, maxParallel, deepDive, modelCredentialId: credentialId };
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
          Applies from the next review. No restart needed.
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
        <span className="field-hint">Comma separated. Rules can target runners by label.</span>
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
        <span className="field-hint">1 means one review at a time.</span>
      </label>
      {(credentials.length > 0 || credentialId) && (
        <label className="field">
          <span className="field-label">Model credential</span>
          <select value={credentialId} onChange={(e) => setCredentialId(e.target.value)}>
            <option value="">
              {defaultCredential ? `Organization default (${defaultCredential.name})` : "Runner's own login"}
            </option>
            {credentials.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
          <span className="field-hint">Used for reviews on this runner, unless the rule names a credential.</span>
        </label>
      )}
      <label className="deep-dive">
        <span>
          <span className="deep-dive-title">Deep dive</span>
          <span className="deep-dive-detail">
            Builds and tests the pull request, sandboxed on this runner.
          </span>
        </span>
        <input type="checkbox" role="switch" className="switch" checked={deepDive} onChange={(e) => setDeepDive(e.target.checked)} />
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
  const runners = useLoad(`runners:${org.slug}`, () => api.listRunnersInfo(org.slug), 3000);
  const credentials = useLoad(`model-credentials:${org.slug}`, () => api.listModelCredentials(org.slug));
  const credentialList = credentials.data ?? [];

  // Keyed by org so a token is never shown under a different organization.
  const [creating, setCreating] = useState<string>();
  const [editState, setEditState] = useState<{ org: string; id: string }>();
  const [revealState, setRevealState] = useState<{ org: string; reveal: Reveal }>();
  const [actionError, setActionError] = useState<string>();
  const [busyId, setBusyId] = useState<string>();
  const [helpOpen, setHelpOpen] = useState(() => window.location.hash === "#troubleshoot");
  const help = useRef<HTMLDetailsElement>(null);
  const [upgradeOpen, setUpgradeOpen] = useState(() => window.location.hash === "#upgrade");
  const upgrade = useRef<HTMLDetailsElement>(null);

  function showUpgrade() {
    setUpgradeOpen(true);
    window.setTimeout(() => upgrade.current?.scrollIntoView({ behavior: "smooth", block: "start" }), 0);
  }

  function showHelp() {
    setHelpOpen(true);
    // After the section has opened, so the browser scrolls to its real place.
    window.setTimeout(() => help.current?.scrollIntoView({ behavior: "smooth", block: "start" }), 0);
  }

  const reveal = revealState?.org === org.slug ? revealState.reveal : undefined;
  const list = runners.data?.runners ?? [];
  const filter = useTableFilter(list, {
    noun: "runners",
    text: (r) => [r.name, r.hostname, r.version, ...(r.labels ?? []), ...(r.harnesses ?? [])],
    facets: [
      {
        key: "status",
        label: "Status",
        options: Object.entries(STATUS).map(([value, s]) => ({ value, label: s.label, test: (r) => r.status === value })),
      },
      {
        key: "version",
        label: "Version",
        options: [
          { value: "current", label: "Up to date", test: (r) => !r.upgradeAvailable },
          { value: "behind", label: "Behind", test: (r) => !!r.upgradeAvailable },
        ],
      },
    ],
  });
  const outdated = list.filter((r) => r.upgradeAvailable);
  // Help is shown only to someone who has the problem it is about.
  const offline = list.some((r) => r.status === "STATUS_OFFLINE");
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
        description="Machines that run the reviews."
        actions={list.length > 0 ? createButton : undefined}
      />

      {actionError && <ErrorBanner message={actionError} />}
      {runners.error && <ErrorBanner message={runners.error} onRetry={() => void runners.reload()} />}

      {showForm && (
        <RunnerForm org={org.slug} credentials={credentialList} onCreated={showToken} onSaved={() => undefined} onCancel={() => setCreating(undefined)} />
      )}
      {editingRunner && (
        <RunnerForm
          key={editingRunner.id}
          org={org.slug}
          runner={editingRunner}
          credentials={credentialList}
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
              A runner reviews pull requests on a machine you control, with the harness installed there. Nothing is
              reviewed until one is online.
            </p>
            {canManage ? createButton : <p className="muted">Ask an admin to create one.</p>}
          </div>
        )
      ) : (
        list.length > 0 && (
          <>
            {filter.bar}
            {filter.rows.length === 0 ? (
              filter.none
            ) : (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th scope="col">Name</th>
                      <th scope="col">Status</th>
                      <th scope="col">Hostname</th>
                      <th scope="col">Harnesses</th>
                      <th scope="col">Labels</th>
                      <th scope="col">Review</th>
                      <th scope="col">Model</th>
                      <th scope="col" className="num">
                        Running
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
                    {filter.rows.map((r) => (
                      <tr key={r.id}>
                        <th scope="row">{r.name}</th>
                        <td>
                          <StatusBadge status={r.status} />
                          {r.status === "STATUS_OFFLINE" && (
                            <button type="button" className="btn-link" onClick={showHelp}>
                              Why?
                            </button>
                          )}
                        </td>
                        <td>{r.hostname || <span className="muted">—</span>}</td>
                        <td>
                          <Chips values={r.harnesses} />
                        </td>
                        <td>
                          <Chips values={r.labels} />
                        </td>
                        <td>{r.deepDive ? "Deep dive" : <span className="muted">Reads only</span>}</td>
                        <td>
                          {r.modelCredentialId ? (
                            (credentialList.find((c) => c.id === r.modelCredentialId)?.name ?? "Its own credential")
                          ) : (
                            <span className="muted">Default</span>
                          )}
                        </td>
                        <td className="num" title={`${r.activeRuns ?? 0} running now, ${r.maxParallel ?? 1} at most`}>
                          {r.status === "STATUS_ONLINE" ? (
                            <>
                              {r.activeRuns ?? 0} <span className="muted">of {r.maxParallel ?? 1}</span>
                            </>
                          ) : (
                            <span className="muted">0 of {r.maxParallel ?? 1}</span>
                          )}
                        </td>
                        <td title={formatDateTime(r.lastSeenAt, "")}>
                          {r.status === "STATUS_ONLINE" ? "now" : timeAgo(r.lastSeenAt)}
                        </td>
                        <td>
                          {r.version ? <code>{r.version}</code> : <span className="muted">—</span>}
                          {r.upgradeAvailable && (
                            <button type="button" className="btn-link" onClick={showUpgrade}>
                              Upgrade
                            </button>
                          )}
                        </td>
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
            )}
          </>
        )
      )}

      {outdated.length > 0 && (
        <details
          ref={upgrade}
          id="upgrade"
          className="panel help"
          open={upgradeOpen}
          onToggle={(e) => setUpgradeOpen(e.currentTarget.open)}
        >
          <summary>
            {outdated.length === 1 ? "A runner is" : `${outdated.length} runners are`} behind this server's version
          </summary>
          <Upgrade
            serverVersion={runners.data?.serverVersion ?? ""}
            command={runners.data?.upgradeCommand ?? ""}
            names={outdated.map((r) => r.name ?? "")}
          />
        </details>
      )}

      {offline && (
        <details
          ref={help}
          id="troubleshoot"
          className="panel help"
          open={helpOpen}
          onToggle={(e) => setHelpOpen(e.currentTarget.open)}
        >
          <summary>A runner is offline, or reviews do not start?</summary>
          <Troubleshooting />
        </details>
      )}
    </>
  );
}
