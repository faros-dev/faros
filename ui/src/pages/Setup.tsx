import { useState, type FormEvent, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { api, type Connection, type Runner } from "../api";
import { errorMessage } from "../api/client";
import { ErrorBanner, Loading, PageHeader } from "../components/ui";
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
        A runner is a small process on a machine you control: your laptop, a workstation or a VM. It checks out each
        pull request and reviews it with the coding harness installed there, so that machine needs{" "}
        <code>reagent</code>, <code>git</code> and a harness such as <code>claude</code> that is logged in. It dials
        out to this server and needs no open ports.
      </p>
      {error && <ErrorBanner message={error} />}
      {reveal ? (
        <TokenReveal reveal={reveal} runner={runnerOf(reveal.runnerId)} onDismiss={() => onReveal(undefined)} />
      ) : offlineName ? (
        <p className="banner banner-warn" role="status">
          Runner <code>{offlineName}</code> is registered but not connected. Start it again on its machine with{" "}
          <code>reagent runner install</code> (or <code>reagent runner start</code>); it needs no token this time.
        </p>
      ) : pending ? (
        <>
          <p>
            Runner <code>{pending.name}</code> was created but has not been started. Its token is shown only once, so
            starting it now takes a new one. Other runners are on the <Link to={runnersPath}>Runners</Link> page.
          </p>
          {canManage ? (
            <div className="form-actions">
              <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void regenerate()}>
                {busy ? "Working…" : "Show a new start command"}
              </button>
            </div>
          ) : (
            <p className="muted">Ask an organization admin for a new token.</p>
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
        <p className="muted">Ask an organization admin to create a runner.</p>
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
        description="Four steps to the first review. Each one is checked off when reagent sees it is done."
      />
      {state.error && <ErrorBanner message={state.error} onRetry={() => void state.reload()} />}
      {current === -1 && (
        <p className="banner banner-ok" role="status">
          Everything is set up. New and updated pull requests in the enabled repositories are reviewed from here on.
          Next, decide what gets reviewed and how under <Link to={`${base}/rules`}>Rules</Link> and{" "}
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
            Reviews are posted by a GitHub App, which is also how reagent hears about pull requests. Creating one takes
            a single confirmation on GitHub; an app you already have can be connected by its credentials instead.
          </p>
          <p className="muted">
            For repositories where you cannot install an app, connect a GitHub account on the same page instead.
          </p>
          {canManage ? (
            <div className="form-actions">
              <Link className="btn btn-primary" to={`${base}/github-apps`}>
                Create or connect a GitHub App
              </Link>
            </div>
          ) : (
            <p className="muted">Ask an organization admin to connect a GitHub App.</p>
          )}
          <p className="muted">GitHub sends you back to the GitHub Apps page. Return here from the sidebar.</p>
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
                The app is installed and reagent can read {repositories.length}{" "}
                {repositories.length === 1 ? "repository" : "repositories"}, but reviews are switched off for all of
                them. That is the default when an app is given access to every repository of an account.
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
                  Install the app on the GitHub account that owns your repositories and pick which ones it may read.
                  Repositories you pick one by one are reviewed right away.
                </p>
              ) : (
                <p>
                  GitHub does not list what an account may review, so add the repositories by name, one by one.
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
                <p className="muted">Ask an organization admin to install the app.</p>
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
            , or push a commit to one that is open. The review starts on its own and shows up here and on the pull
            request. Drafts and pull requests from forks are skipped. In a repository added by hand for a GitHub
            account, nothing starts on its own: ask for the review as below.
          </p>
          <p>
            For a pull request that is already open, comment <code>/review</code> on it, or choose{" "}
            <strong>Review a pull request</strong> on the Runs page.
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
