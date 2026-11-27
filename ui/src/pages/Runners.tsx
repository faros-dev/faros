import { useRef, useState, type FormEvent } from "react";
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

/** What a runner can check in a pull request before the review, in the server's order. */
const CHECKS: { name: string; label: string; detail: string }[] = [
  {
    name: "go",
    label: "Go",
    detail:
      "compiles the Go modules the pull request touches (go build, go vet). Downloads the pull request's dependencies onto the runner's machine",
  },
  { name: "python", label: "Python", detail: "parses the changed .py files" },
  { name: "javascript", label: "JavaScript", detail: "parses the changed .js, .mjs and .cjs files with node --check" },
  { name: "java", label: "Java", detail: "parses the changed .java files with javac, without resolving dependencies" },
  { name: "ruby", label: "Ruby", detail: "parses the changed .rb files with ruby -c" },
  { name: "php", label: "PHP", detail: "parses the changed .php files with php -l" },
  { name: "shell", label: "Shell", detail: "parses the changed .sh and .bash files with bash -n" },
];

/** How to move runners to the server's version, on the machines they run on. */
function Upgrade({ serverVersion, command, names }: { serverVersion: string; command: string; names: string[] }) {
  return (
    <>
      <p>
        {names.join(", ")} {names.length === 1 ? "runs" : "run"} an older reagent than this server (
        <code>{serverVersion}</code>). Reviews still work; newer settings, such as checks, may not until the runner is
        upgraded. Run this on the runner's machine: the <em>Hostname</em> column says which one.
      </p>
      {command ? (
        <CopyBlock label="Upgrade (macOS, Linux)" value={command} />
      ) : (
        <p>
          Install reagent {serverVersion} on that machine, then run <code>reagent runner restart</code> with the new
          binary.
        </p>
      )}
      <dl className="help-list">
        <dt>Installed as a service</dt>
        <dd>
          That is all. The first half installs the new reagent in <code>~/.local/bin</code>; the second points the
          launchd agent (macOS) or systemd user unit (Linux) at it and restarts it. The runner keeps its registration
          and its settings here. A review running on that machine at that moment is cut off.
        </dd>
        <dt>Started by hand with reagent runner start</dt>
        <dd>
          The second half finds no service, changes nothing and says so. Stop the runner and start it again from the
          new binary.
        </dd>
        <dt>Installed as a cluster agent</dt>
        <dd>
          Upgrade the chart instead:{" "}
          <code>helm upgrade reagent-agent oci://ghcr.io/railgrid/charts/reagent-agent -n reagent-agent --reuse-values</code>
        </dd>
      </dl>
      <p className="muted">The Version column changes once the runner has connected again.</p>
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
      {reveal.installCommand && (
        <>
          <CopyBlock label="1. Get reagent on that machine (macOS, Linux)" value={reveal.installCommand} />
          <p className="muted">
            Downloads the <code>reagent</code> binary from this server into <code>~/.local/bin</code>. Skip it where
            reagent is already installed; run it again to upgrade.
          </p>
        </>
      )}
      {reveal.serviceInstallCommand && (
        <>
          <CopyBlock label={reveal.installCommand ? "2. Install the runner as a service" : "Install as a service (macOS, Linux)"} value={reveal.serviceInstallCommand} />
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

// The service names below are the ones `reagent runner install` uses
// (pkg/runner/install.go).
const LAUNCHD_SERVICE = "gui/$(id -u)/ai.railgrid.reagent.runner";
const SYSTEMD_UNIT = "reagent-runner.service";

/** How to find out why a runner is offline, on the machine it runs on. */
function Troubleshooting() {
  return (
    <>
      <p>
        A runner is <strong>Offline</strong> when the server holds no connection from it. The runner is the side that
        connects, so the place to look is the machine it runs on: the <em>Hostname</em> column says which one.
      </p>
      <CopyBlock label="On that machine" value="reagent runner status" />
      <p className="muted">
        Shows whether the runner is registered there, whether its service is running, the end of its log and what to
        do about what it finds. It changes nothing. A reagent that does not know this command yet is older than the
        command; use the ones below.
      </p>

      <details className="help-group">
        <summary>Installed as a service on macOS</summary>
        <CopyBlock label="Is it running?" value={`launchctl print ${LAUNCHD_SERVICE} | grep -E "state =|pid =|last exit"`} />
        <p className="muted">
          <code>state = running</code> with a <code>pid</code> means the process is alive. An error instead means the
          service is not loaded: run <code>reagent runner install</code> again, from a terminal on the Mac itself and
          not over SSH. It needs no token on a machine that is already registered.
        </p>
        <CopyBlock label="Read its log" value="tail -n 50 ~/Library/Logs/reagent-runner.log" />
        <CopyBlock label="Restart it" value={`launchctl kickstart -k ${LAUNCHD_SERVICE}`} />
        <p className="muted">It runs only while you are logged in to the Mac, and not while the Mac sleeps.</p>
      </details>

      <details className="help-group">
        <summary>Installed as a service on Linux</summary>
        <CopyBlock label="Is it running?" value={`systemctl --user status ${SYSTEMD_UNIT}`} />
        <CopyBlock label="Read its log" value={`journalctl --user -u ${SYSTEMD_UNIT} -n 50`} />
        <CopyBlock label="Restart it" value={`systemctl --user restart ${SYSTEMD_UNIT}`} />
        <p className="muted">
          If it stops whenever you log out, lingering is off for your user:{" "}
          <code>sudo loginctl enable-linger $USER</code> keeps it running.
        </p>
      </details>

      <details className="help-group">
        <summary>Started in a terminal, or as a cluster agent</summary>
        <p className="muted">
          <code>reagent runner start</code> writes its log to the terminal it was started in and stops when that
          terminal closes; install it as a service to keep it running. A cluster agent logs in its pod:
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
            Two processes are using the same registration and keep taking each other's place: usually{" "}
            <code>reagent runner start</code> left open in a terminal next to the service. Find them with{" "}
            <code>pgrep -fl "reagent runner"</code> and stop one.
          </dd>
          <dt>
            <code>disconnected, retrying</code> with <code>no such host</code>, <code>connection refused</code> or a
            timeout
          </dt>
          <dd>The machine cannot reach this server: no network, a VPN or a proxy. The runner retries by itself.</dd>
          <dt>
            <code>the server no longer accepts this runner's credential</code>
          </dt>
          <dd>
            The runner was deleted here. Create a new one, remove the old state directory on the machine and run the
            new install command.
          </dd>
          <dt>The runner is Online but reviews fail to start</dt>
          <dd>
            The service found no coding harness. It uses the <code>PATH</code> of the shell it was installed from, so
            run <code>reagent runner install</code> again from a shell where <code>claude</code> (or your harness)
            works. Each failed review says why on its page under Runs.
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
  const [checks, setChecks] = useState<string[]>(runner?.checks ?? []);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      const parsed = [...new Set(labels.split(",").map((l) => l.trim()).filter(Boolean))];
      const body = { name: name.trim(), labels: parsed, maxParallel, checks };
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
      <fieldset className="field">
        <legend className="field-label">Checks before a review</legend>
        <span className="field-hint">
          The reviewer only reads code. With a check on, this runner runs it on every pull request first and hands the
          output to the reviewer. Nothing from the pull request is executed, and no tests run. A check needs its tool
          installed on the runner's machine; without it the review says the check was skipped.
        </span>
        {CHECKS.map((c) => (
          <label key={c.name} className="choice">
            <input
              type="checkbox"
              role="switch"
              className="switch"
              checked={checks.includes(c.name)}
              onChange={(e) =>
                setChecks(CHECKS.map((k) => k.name).filter((n) => (n === c.name ? e.target.checked : checks.includes(n))))
              }
            />
            <span>
              {c.label}
              <span className="muted"> — {c.detail}</span>
            </span>
          </label>
        ))}
      </fieldset>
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
  const outdated = list.filter((r) => r.upgradeAvailable);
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
                  <th scope="col">Checks</th>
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
                    <td>
                      <Chips values={r.checks} />
                    </td>
                    <td className="num">{r.maxParallel ?? 1}</td>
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

      {list.length > 0 && (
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
