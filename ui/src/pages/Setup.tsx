import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { api, type Connection, type Runner } from "../api";
import { errorMessage } from "../api/client";
import { CopyBlock, ErrorBanner, Loading, PageHeader } from "../components/ui";

/** The one command that does every step below from a terminal. */
function OneCommand({ org }: { org: string }) {
  const server = window.location.origin;
  // The server hands out the binary only when it was built with downloads;
  // without them the install line would fail, so it is shown only when
  // install.sh answers.
  const [installs, setInstalls] = useState<boolean>();
  useEffect(() => {
    let cancelled = false;
    fetch("/install.sh", { method: "HEAD" })
      .then((res) => !cancelled && setInstalls(res.ok))
      .catch(() => !cancelled && setInstalls(false));
    return () => {
      cancelled = true;
    };
  }, []);
  const setup = `faros setup --server ${server} --org ${org}`;
  const command = installs ? `curl -fsSL ${server}/install.sh | sh && ~/.local/bin/${setup}` : setup;
  return (
    <section className="card" aria-label="Set up from a terminal">
      <CopyBlock label="Or do all of it from a terminal on the machine that will run reviews (macOS, Linux)" value={command} />
      <p className="muted">
        It signs you in, makes that machine a runner, installs the GitHub App on your repositories and turns
        reviews on. Run it again at any time; it only does what is missing.
      </p>
    </section>
  );
}
import { RunStatusBadge } from "../lib/runs";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";
import { TokenReveal, toReveal, type Reveal } from "./Runners";

type StepState = "done" | "current" | "later";

function Step({
  number,
  title,
  state,
  summary,
  children,
}: {
  number: number;
  title: string;
  state: StepState;
  /** One line shown when the step is done. */
  summary?: ReactNode;
  /** What to do, shown while the step is the current one. */
  children?: ReactNode;
}) {
  return (
    <li className={`step step-${state}`} aria-current={state === "current" ? "step" : undefined}>
      <span className="step-marker" aria-hidden="true">
        {state === "done" ? "✓" : number}
      </span>
      <div className="step-body">
        <h2>
          {title}
          <span className="visually-hidden">
            {state === "done" ? " (done)" : state === "current" ? " (next)" : " (later)"}
          </span>
        </h2>
        {state === "done" && summary && <p className="muted">{summary}</p>}
        {state === "current" && children}
      </div>
    </li>
  );
}

/** Creates the organization's first runner and shows how to start it. */
function RunnerStep({
  org,
  canManage,
  pending,
  offlineName,
  reveal,
  onReveal,
  runnerOf,
}: {
  org: string;
  canManage: boolean;
  /** A runner that was created but has not registered yet. */
  pending?: Runner;
  /** A runner that registered and is not connected now. */
  offlineName?: string;
  reveal: Reveal | undefined;
  onReveal: (r: Reveal | undefined) => void;
  runnerOf: (id: string) => Runner | undefined;
}) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const runnersPath = `/orgs/${encodeURIComponent(org)}/runners`;

  async function create(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      onReveal(toReveal(await api.createRunner(org, { name: name.trim(), labels: [], maxParallel: 1 })));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  async function regenerate() {
    if (!pending?.id) return;
    setBusy(true);
    setError(undefined);
    try {
      onReveal(toReveal(await api.regenerateRunnerToken(org, pending.id)));
    } catch (err) {
      setError(`Could not regenerate the token for ${pending.name}: ${errorMessage(err)}`);
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <p>
        A runner reviews pull requests on a machine you control. The machine needs <code>faros</code>,{" "}
        <code>git</code> and a logged-in harness such as <code>claude</code>. No open ports.
      </p>
      {error && <ErrorBanner message={error} />}
      {reveal ? (
        <TokenReveal reveal={reveal} runner={runnerOf(reveal.runnerId)} onDismiss={() => onReveal(undefined)} />
      ) : offlineName ? (
        <p className="banner banner-warn" role="status">
          Runner <code>{offlineName}</code> is offline. Start it on its machine with{" "}
          <code>faros runner install</code> or <code>faros runner start</code>. No token needed.
        </p>
      ) : pending ? (
        <>
          <p>
            Runner <code>{pending.name}</code> has not been started. Its token was shown once, so it needs a new
            one. See also <Link to={runnersPath}>Runners</Link>.
          </p>
          {canManage ? (
            <div className="form-actions">
              <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void regenerate()}>
                {busy ? "Working…" : "Show a new start command"}
              </button>
            </div>
          ) : (
            <p className="muted">Ask an admin for a new token.</p>
          )}
        </>
      ) : canManage ? (
        <form className="form-row" onSubmit={create} aria-label="Create runner">
          <label className="field">
            <span className="field-label">Runner name</span>
            <input value={name} onChange={(e) => setName(e.target.value)} placeholder="my-laptop" required spellCheck={false} />
          </label>
          <button type="submit" className="btn btn-primary" disabled={busy || !name.trim()}>
            {busy ? "Creating…" : "Create runner"}
          </button>
        </form>
      ) : (
        <p className="muted">Ask an admin to create a runner.</p>
      )}
    </>
  );
}

/** Sends the browser to GitHub to install one connected app. */
function InstallButton({ org, connection, primary }: { org: string; connection: Connection; primary: boolean }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const name = connection.name || connection.github?.slug || "GitHub App";

  async function install() {
    if (!connection.id) return;
    setBusy(true);
    setError(undefined);
    try {
      const res = await api.startInstallation(org, connection.id);
      if (!res.url) throw new Error("The server did not return an installation URL.");
      window.location.assign(res.url);
    } catch (err) {
      setError(`Could not start the installation of ${name}: ${errorMessage(err)}`);
      setBusy(false);
    }
  }

  return (
    <>
      {error && <ErrorBanner message={error} />}
      <button type="button" className={primary ? "btn btn-primary" : "btn"} disabled={busy} onClick={() => void install()}>
        {busy ? "Opening GitHub…" : `Install ${name} on GitHub`}
      </button>
    </>
  );
}

/** The steps from an empty organization to its first review, each checked against what exists. */
export function Setup() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const base = `/orgs/${encodeURIComponent(org.slug)}`;

  // Polled, so a step ticks off while the user is in a terminal or on GitHub.
  const state = useLoad(
    `setup:${org.slug}`,
    async () => {
      const [runners, connections, installations, repositories, runs] = await Promise.all([
        api.listRunners(org.slug),
        api.listConnections(org.slug),
        api.listInstallations(org.slug),
        api.listRepositories(org.slug),
        api.listRuns(org.slug),
      ]);
      return { runners, connections: connections.connections ?? [], installations, repositories, runs };
    },
    3000,
  );
  // Keyed by org so a token is never shown under a different organization.
  const [revealState, setRevealState] = useState<{ org: string; reveal: Reveal }>();
  const reveal = revealState?.org === org.slug ? revealState.reveal : undefined;

  if (state.loading) return <Loading label="Checking what is set up" />;
  if (!state.data) {
    return <ErrorBanner message={state.error ?? "Could not load the setup state."} onRetry={() => void state.reload()} />;
  }
  const { runners, connections, installations: allInstallations, repositories, runs } = state.data;
  // A GitHub account is not installed anywhere; its repositories are added by hand.
  const apps = connections.filter((c) => !c.githubUser);
  const accounts = connections.filter((c) => c.githubUser);
  const installations = allInstallations.filter((i) => !i.manual);

  const online = runners.filter((r) => r.status === "STATUS_ONLINE");
  const enabled = repositories.filter((r) => r.enabled);
  const lastRun = runs[0];
  const done = [online.length > 0, connections.length > 0, enabled.length > 0, runs.length > 0];
  const current = done.indexOf(false);
  const stateOf = (i: number): StepState => (done[i] ? "done" : i === current ? "current" : "later");
  const firstRepo = enabled[0];

  return (
    <>
      <PageHeader
        title="Get started"
        description="Four steps to the first review."
      />
      {state.error && <ErrorBanner message={state.error} onRetry={() => void state.reload()} />}
      {current !== -1 && canManage && <OneCommand org={org.slug} />}
      {current === -1 && (
        <p className="banner banner-ok" role="status">
          All set. Tune what gets reviewed under <Link to={`${base}/rules`}>Rules</Link> and{" "}
          <Link to={`${base}/prompts`}>Prompts</Link>.
        </p>
      )}

      <ol className="steps">
        <Step
          number={1}
          title="Start a runner"
          state={stateOf(0)}
          summary={
            <>
              {online.length === 1 ? (
                <>
                  <code>{online[0].name}</code> is online
                </>
              ) : (
                `${online.length} runners are online`
              )}
              . <Link to={`${base}/runners`}>Runners</Link>
            </>
          }
        >
          <RunnerStep
            org={org.slug}
            canManage={canManage}
            pending={runners.find((r) => r.status === "STATUS_PENDING")}
            offlineName={runners.find((r) => r.status === "STATUS_OFFLINE")?.name}
            reveal={reveal}
            onReveal={(r) => {
              setRevealState(r ? { org: org.slug, reveal: r } : undefined);
              void state.reload();
            }}
            runnerOf={(id) => runners.find((r) => r.id === id)}
          />
        </Step>

        <Step
          number={2}
          title="Connect to GitHub"
          state={stateOf(1)}
          summary={
            <>
              {connections.map((c) => c.name || c.github?.slug || "GitHub App").join(", ")} is connected.{" "}
              <Link to={`${base}/github-apps`}>GitHub Apps</Link>
            </>
          }
        >
          <p>
            A GitHub App posts the reviews and tells faros about pull requests. Create one, or connect one you have.
          </p>
          <p className="muted">Where you cannot install an app, connect a GitHub account instead.</p>
          {canManage ? (
            <div className="form-actions">
              <Link className="btn btn-primary" to={`${base}/github-apps`}>
                Create or connect a GitHub App
              </Link>
            </div>
          ) : (
            <p className="muted">Ask an admin to connect a GitHub App.</p>
          )}
        </Step>

        <Step
          number={3}
          title="Choose repositories"
          state={stateOf(2)}
          summary={
            <>
              {enabled.length === 1 ? (
                <>
                  <code>{enabled[0].fullName}</code> is reviewed
                </>
              ) : (
                `${enabled.length} repositories are reviewed`
              )}
              . <Link to={`${base}/repositories`}>Repositories</Link>
            </>
          }
        >
          {repositories.length > 0 ? (
            <>
              <p>
                The app can read {repositories.length} {repositories.length === 1 ? "repository" : "repositories"}, but
                reviews are off for all of them.
              </p>
              <div className="form-actions">
                <Link className="btn btn-primary" to={`${base}/repositories`}>
                  Turn on reviews for a repository
                </Link>
              </div>
            </>
          ) : (
            <>
              {apps.length > 0 || accounts.length === 0 ? (
                <p>
                  Install the app on the account that owns your repositories and pick the ones to review.
                </p>
              ) : (
                <p>
                  Add the repositories to review by name.
                </p>
              )}
              {installations.length > 0 && (
                <p className="banner banner-warn" role="status">
                  The app is installed on {installations.map((i) => i.accountName).join(", ")}, but it was given no
                  repositories. Install again and select some.
                </p>
              )}
              {canManage ? (
                <div className="form-actions">
                  {apps.map((c, i) => (
                    <InstallButton key={c.id} org={org.slug} connection={c} primary={i === 0} />
                  ))}
                  {accounts.length > 0 && (
                    <Link className={apps.length > 0 ? "btn" : "btn btn-primary"} to={`${base}/repositories`}>
                      Add a repository for {accounts[0].githubUser?.login || accounts[0].name}
                    </Link>
                  )}
                </div>
              ) : (
                <p className="muted">Ask an admin to install the app.</p>
              )}
            </>
          )}
        </Step>

        <Step
          number={4}
          title="Get the first review"
          state={stateOf(3)}
          summary={
            lastRun && (
              <>
                Latest: <RunStatusBadge status={lastRun.status} />{" "}
                <Link to={`${base}/runs/${encodeURIComponent(lastRun.id ?? "")}`}>
                  {lastRun.repository}#{lastRun.pullRequestNumber}
                </Link>
                . <Link to={`${base}/runs`}>All runs</Link>
              </>
            )
          }
        >
          <p>
            Open a pull request in{" "}
            {firstRepo?.htmlUrl ? (
              <a href={firstRepo.htmlUrl} target="_blank" rel="noreferrer">
                {firstRepo.fullName}
              </a>
            ) : (
              "an enabled repository"
            )}
            , or push to an open one. Drafts and forks are skipped.
          </p>
          <p>
            For an open pull request, or a repository added by hand, comment <code>/review</code> or start a review
            from the Runs page.
          </p>
          <div className="form-actions">
            <Link className="btn btn-primary" to={`${base}/runs`}>
              Open Runs
            </Link>
          </div>
        </Step>
      </ol>
    </>
  );
}
