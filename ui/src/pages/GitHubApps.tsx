import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import {
  api,
  type Connection,
  type ConnectionCheck,
  type ConnectionScope,
  type GitHubAppCredentials,
  type GitHubAppRequirements,
  type PermissionCheck,
  type Installation,
  type WebhookDelivery,
  type WebhookDeliveryStatus,
} from "../api";
import { errorMessage } from "../api/client";
import { Avatar, ConfirmButton, CopyBlock, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { formatDateTime, timeAgo } from "../lib/time";
import { useFlash } from "../lib/useFlash";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const FLASH_KEYS = ["created", "error"] as const;

const EMPTY_CREDENTIALS: GitHubAppCredentials = { privateKey: "", clientId: "", clientSecret: "", webhookSecret: "" };

function ScopeChoice({
  org,
  scopes,
  scope,
  onChange,
}: {
  org: string;
  scopes: ConnectionScope[];
  scope: ConnectionScope;
  onChange: (s: ConnectionScope) => void;
}) {
  if (scopes.length === 1) {
    return (
      <p className="muted">
        {scope === "CONNECTION_SCOPE_INSTANCE"
          ? "This app will be shared by everyone on this instance."
          : `This app will be usable only by ${org}.`}
      </p>
    );
  }
  return (
    <fieldset className="field">
      <legend className="field-label">Who can use it</legend>
      {scopes.map((s) => (
        <label key={s} className="choice">
          <input type="radio" name="scope" checked={scope === s} onChange={() => onChange(s)} />
          <span>{s === "CONNECTION_SCOPE_INSTANCE" ? "For everyone on this instance" : `Only for ${org}`}</span>
        </label>
      ))}
    </fieldset>
  );
}

function PermissionTable({ permissions, showGranted }: { permissions: PermissionCheck[]; showGranted: boolean }) {
  return (
    <div className="table-wrap">
      <table>
        <thead>
          <tr>
            <th scope="col">Repository permission</th>
            <th scope="col">Needed</th>
            {showGranted && <th scope="col">Granted</th>}
            <th scope="col">Used for</th>
          </tr>
        </thead>
        <tbody>
          {permissions.map((p) => (
            <tr key={p.name}>
              <th scope="row">
                <code>{p.name}</code>
              </th>
              <td>{p.required}</td>
              {showGranted && (
                <td>
                  <span className={`badge ${p.ok ? "badge-online" : "badge-failed"}`}>{p.granted || "none"}</span>
                </td>
              )}
              <td className="wrap">{p.purpose}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** The fields shared by connecting an existing app and replacing a connected app's credentials. */
function CredentialFields({
  value,
  onChange,
  editing,
}: {
  value: GitHubAppCredentials;
  onChange: (v: GitHubAppCredentials) => void;
  editing: boolean;
}) {
  const keep = editing ? "Leave empty to keep the stored one." : undefined;
  return (
    <>
      <label className="field">
        <span className="field-label">Private key</span>
        <textarea
          value={value.privateKey}
          onChange={(e) => onChange({ ...value, privateKey: e.target.value })}
          rows={5}
          required={!editing}
          spellCheck={false}
          autoComplete="off"
          placeholder="-----BEGIN RSA PRIVATE KEY-----"
        />
        <span className="field-hint">
          The contents of the .pem file from “Generate a private key” on the app's settings page. {keep}
        </span>
      </label>
      <div className="form-row">
        <label className="field">
          <span className="field-label">Client ID</span>
          <input
            value={value.clientId}
            onChange={(e) => onChange({ ...value, clientId: e.target.value })}
            required={!editing}
            spellCheck={false}
            autoComplete="off"
            placeholder="Iv23li…"
          />
          {keep && <span className="field-hint">{keep}</span>}
        </label>
        <label className="field">
          <span className="field-label">Client secret</span>
          <input
            type="password"
            value={value.clientSecret}
            onChange={(e) => onChange({ ...value, clientSecret: e.target.value })}
            required={!editing}
            autoComplete="new-password"
          />
          {keep && <span className="field-hint">{keep}</span>}
        </label>
      </div>
      <label className="field">
        <span className="field-label">Webhook secret</span>
        <input
          type="password"
          value={value.webhookSecret}
          onChange={(e) => onChange({ ...value, webhookSecret: e.target.value })}
          autoComplete="new-password"
        />
        <span className="field-hint">
          The secret set on the app's webhook. Without it pull requests do not trigger reviews. {keep}
        </span>
      </label>
    </>
  );
}

function ConnectAppForm({
  org,
  scopes,
  requirements,
  onConnected,
  onCancel,
}: {
  org: string;
  scopes: ConnectionScope[];
  requirements: GitHubAppRequirements | undefined;
  onConnected: () => Promise<void>;
  onCancel: () => void;
}) {
  const [scope, setScope] = useState<ConnectionScope>(scopes[0]);
  const [appId, setAppId] = useState("");
  const [credentials, setCredentials] = useState(EMPTY_CREDENTIALS);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await api.connectGitHubApp(org, { scope, appId: appId.trim(), ...credentials });
      await onConnected();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  const events = (requirements?.events ?? []).map((e) => e.name).filter(Boolean);

  return (
    <form className="panel form form-wide" onSubmit={submit} aria-label="Connect an existing GitHub App">
      <h2>Connect an existing GitHub App</h2>
      <p className="muted">
        For an app you already have, or one your GitHub administrators create for you. reagent signs in to GitHub as the
        app to check the credentials; they are stored encrypted and never shown again.
      </p>
      {error && <ErrorBanner message={error} />}

      <fieldset className="form-section">
        <legend>1. Set the app up on GitHub</legend>
        <p className="muted">On the app's settings page, before connecting it here:</p>
        {requirements?.callbackUrl && <CopyBlock label="Callback URL" value={requirements.callbackUrl} />}
        <p className="muted">
          Switch on <strong>Request user authorization (OAuth) during installation</strong>. It is how reagent confirms
          that whoever installs the app owns the installation.
        </p>
        {requirements?.webhookUrl ? (
          <>
            <CopyBlock label="Webhook URL (active, with a secret of your choice)" value={requirements.webhookUrl} />
            {events.length > 0 && (
              <p className="muted">
                Subscribe to events:{" "}
                {events.map((e, i) => (
                  <span key={e}>
                    {i > 0 && ", "}
                    <code>{e}</code>
                  </span>
                ))}
                .
              </p>
            )}
          </>
        ) : (
          <p className="banner banner-warn">
            This server has no public webhook URL, so GitHub cannot notify it. Leave the app's webhook off; reviews can
            still be started by hand.
          </p>
        )}
        {requirements?.permissions && <PermissionTable permissions={requirements.permissions} showGranted={false} />}
      </fieldset>

      <fieldset className="form-section">
        <legend>2. Paste its credentials</legend>
        <ScopeChoice org={org} scopes={scopes} scope={scope} onChange={setScope} />
        <label className="field field-narrow">
          <span className="field-label">App ID</span>
          <input
            value={appId}
            onChange={(e) => setAppId(e.target.value)}
            required
            spellCheck={false}
            autoComplete="off"
            placeholder="123456"
          />
        </label>
        <CredentialFields value={credentials} onChange={setCredentials} editing={false} />
      </fieldset>

      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? "Checking with GitHub…" : "Connect app"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function EditCredentialsForm({
  org,
  connection,
  onSaved,
  onCancel,
}: {
  org: string;
  connection: Connection;
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const [credentials, setCredentials] = useState(EMPTY_CREDENTIALS);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const name = connection.name || "GitHub App";

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await api.updateGitHubApp(org, connection.id ?? "", credentials);
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="form form-wide" onSubmit={submit} aria-label={`Edit credentials of ${name}`}>
      <h3>Edit credentials</h3>
      <p className="muted">
        Use this after rotating a key or secret on GitHub. Saving also re-reads the app's name and owner from GitHub, so
        saving with every field empty refreshes those alone.
      </p>
      {error && <ErrorBanner message={error} />}
      <CredentialFields value={credentials} onChange={setCredentials} editing />
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? "Checking with GitHub…" : "Save"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** What GitHub says the app may do, against what reviews need. */
function PermissionCheckPanel({ org, connection, version }: { org: string; connection: Connection; version: number }) {
  const id = connection.id ?? "";
  // The version changes when credentials are saved or installations change, which reruns the check.
  const check = useLoad<ConnectionCheck>(`check:${org}:${id}:${version}`, () => api.checkConnection(org, id));
  const [rechecking, setRechecking] = useState(false);

  async function recheck() {
    setRechecking(true);
    await check.reload();
    setRechecking(false);
  }

  const recheckButton = (
    <button type="button" className="btn btn-small" disabled={rechecking} onClick={() => void recheck()}>
      {rechecking ? "Checking…" : "Check again"}
    </button>
  );

  if (check.loading) return <Loading label="Checking permissions with GitHub" />;
  if (!check.data) {
    return (
      <div className="stack-small">
        <p className="banner banner-warn" role="alert">
          The app's permissions could not be checked: {check.error}
        </p>
        <div>{recheckButton}</div>
      </div>
    );
  }
  const data = check.data;
  const problems = data.problems ?? [];
  const lagging = (data.installations ?? []).filter((i) => !i.ok && !i.error && i.htmlUrl);

  return (
    <div className="stack-small">
      {problems.length === 0 ? (
        <p className="banner banner-ok" role="status">
          The app has every permission and event reviews need.
        </p>
      ) : (
        <div className="banner banner-warn" role="alert">
          <strong>{problems.length === 1 ? "One thing needs attention on GitHub" : "These need attention on GitHub"}</strong>
          <ul>
            {problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        </div>
      )}
      <div className="card-actions">
        {problems.length > 0 && data.settingsUrl && (
          <a className="btn btn-small" href={data.settingsUrl} target="_blank" rel="noreferrer">
            App permissions on GitHub
          </a>
        )}
        {lagging.map((i) => (
          <a key={i.installationId} className="btn btn-small" href={i.htmlUrl} target="_blank" rel="noreferrer">
            Review permissions for {i.accountName}
          </a>
        ))}
        {recheckButton}
      </div>
      <details>
        <summary>Permissions and events</summary>
        <PermissionTable permissions={data.permissions ?? []} showGranted />
        <p className="muted">
          Events:{" "}
          {(data.events ?? []).map((e, i) => (
            <span key={e.name}>
              {i > 0 && ", "}
              <code>{e.name}</code> {e.subscribed ? "✓" : "(not subscribed)"}
            </span>
          ))}
        </p>
        <p className="muted">Webhook URL at GitHub: {data.webhookUrl ? <code>{data.webhookUrl}</code> : "none"}</p>
      </details>
    </div>
  );
}

const DELIVERY_STATUS: Record<string, { label: string; className: string }> = {
  STATUS_PROCESSED: { label: "Processed", className: "badge-online" },
  STATUS_IGNORED: { label: "Ignored", className: "badge-offline" },
  STATUS_FAILED: { label: "Failed", className: "badge-failed" },
};

function DeliveryBadge({ status }: { status: WebhookDeliveryStatus | undefined }) {
  const s = (status && DELIVERY_STATUS[status]) || { label: "Unknown", className: "badge-offline" };
  return <span className={`badge ${s.className}`}>{s.label}</span>;
}

/** GitHub only accepts an app manifest as a top-level form POST, so fetch cannot be used. */
function postManifest(actionUrl: string, manifest: string) {
  const form = document.createElement("form");
  form.method = "post";
  form.action = actionUrl;
  const input = document.createElement("input");
  input.type = "hidden";
  input.name = "manifest";
  input.value = manifest;
  form.appendChild(input);
  document.body.appendChild(form);
  form.submit();
}

function CreateAppForm({
  org,
  scopes,
  onCancel,
}: {
  org: string;
  scopes: ConnectionScope[];
  onCancel: () => void;
}) {
  const [scope, setScope] = useState<ConnectionScope>(scopes[0]);
  const [githubOwner, setGithubOwner] = useState("");
  const [appName, setAppName] = useState(`reagent-${org}`);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      const res = await api.startGitHubAppManifest(org, {
        scope,
        githubOwner: githubOwner.trim(),
        appName: appName.trim(),
      });
      if (!res.actionUrl || !res.manifest) throw new Error("The server did not return an app manifest.");
      // Leaves the page; the button stays busy until GitHub loads.
      postManifest(res.actionUrl, res.manifest);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form" onSubmit={submit} aria-label="Create GitHub App">
      <h2>Create GitHub App</h2>
      <p className="muted">
        You will be sent to GitHub to confirm. GitHub creates the app with the permissions reagent needs and hands the
        credentials back to this server.
      </p>
      {error && <ErrorBanner message={error} />}

      <ScopeChoice org={org} scopes={scopes} scope={scope} onChange={setScope} />

      <label className="field">
        <span className="field-label">App name</span>
        <input value={appName} onChange={(e) => setAppName(e.target.value)} required spellCheck={false} maxLength={34} />
        <span className="field-hint">
          GitHub App names are unique across all of GitHub. You can change it on the next screen if this one is taken.
        </span>
      </label>
      <label className="field">
        <span className="field-label">GitHub organization that will own the app</span>
        <input
          value={githubOwner}
          onChange={(e) => setGithubOwner(e.target.value)}
          placeholder="my-github-org"
          spellCheck={false}
          autoCapitalize="none"
        />
        <span className="field-hint">
          Optional. Leave empty to create it under your personal GitHub account. Either way the app is public on GitHub,
          so it can be installed on any account you choose; installing it elsewhere gives nobody access to reviews here.
        </span>
      </label>
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !appName.trim()}>
          {busy ? "Opening GitHub…" : "Continue on GitHub"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function InstallationRow({
  org,
  installation,
  canManage,
  onChanged,
  onError,
}: {
  org: string;
  installation: Installation;
  canManage: boolean;
  onChanged: () => Promise<void>;
  onError: (message: string | undefined) => void;
}) {
  const [syncing, setSyncing] = useState(false);
  const id = installation.id ?? "";
  const name = installation.accountName || "Unknown account";
  const count = installation.repositoryCount ?? 0;

  async function sync() {
    setSyncing(true);
    onError(undefined);
    try {
      await api.syncInstallation(org, id);
      await onChanged();
    } catch (err) {
      onError(`Could not sync ${name}: ${errorMessage(err)}`);
    } finally {
      setSyncing(false);
    }
  }

  async function disconnect() {
    onError(undefined);
    try {
      await api.deleteInstallation(org, id);
      await onChanged();
    } catch (err) {
      onError(`Could not disconnect ${name}: ${errorMessage(err)}`);
    }
  }

  return (
    <li className="install-row">
      <div className="install-account">
        <Avatar url={installation.accountAvatarUrl} login={installation.accountName} />
        <strong>{name}</strong>
        {installation.accountType && <span className="muted">{installation.accountType}</span>}
        <span className="chip">{installation.allRepositories ? "All repositories" : "Selected repositories"}</span>
        <span className="muted">
          {count} {count === 1 ? "repository" : "repositories"}
        </span>
        {installation.suspended && <span className="badge badge-pending">Suspended</span>}
      </div>
      <div className="card-actions">
        {installation.htmlUrl && (
          <a className="btn btn-small" href={installation.htmlUrl} target="_blank" rel="noreferrer">
            Configure on GitHub
          </a>
        )}
        {canManage && (
          <>
            <button type="button" className="btn btn-small" disabled={syncing} onClick={() => void sync()}>
              {syncing ? "Syncing…" : "Sync"}
            </button>
            <ConfirmButton label="Disconnect" confirmLabel="Disconnect (stays installed on GitHub)" onConfirm={disconnect} />
          </>
        )}
      </div>
    </li>
  );
}

function ConnectionCard({
  org,
  connection,
  installations,
  canInstall,
  onChanged,
  onError,
}: {
  org: string;
  connection: Connection;
  installations: Installation[];
  canInstall: boolean;
  onChanged: () => Promise<void>;
  onError: (message: string | undefined) => void;
}) {
  const [installing, setInstalling] = useState(false);
  const [editing, setEditing] = useState(false);
  const [checkVersion, setCheckVersion] = useState(0);
  const id = connection.id ?? "";
  const name = connection.name || connection.github?.slug || "GitHub App";

  async function install() {
    setInstalling(true);
    onError(undefined);
    try {
      const res = await api.startInstallation(org, id);
      if (!res.url) throw new Error("The server did not return an installation URL.");
      window.location.assign(res.url);
    } catch (err) {
      onError(`Could not start the installation of ${name}: ${errorMessage(err)}`);
      setInstalling(false);
    }
  }

  async function remove() {
    onError(undefined);
    try {
      await api.deleteConnection(org, id);
      await onChanged();
    } catch (err) {
      onError(`Could not remove ${name}: ${errorMessage(err)}`);
    }
  }

  return (
    <section className="panel" aria-label={name}>
      <div className="card-head">
        <div>
          <div className="card-title">
            <h2>
              {connection.github?.htmlUrl ? (
                <a href={connection.github.htmlUrl} target="_blank" rel="noreferrer">
                  {name}
                </a>
              ) : (
                name
              )}
            </h2>
            <span className="badge badge-plain badge-offline">
              {connection.scope === "CONNECTION_SCOPE_INSTANCE" ? "Shared by this instance" : "Owned by this organization"}
            </span>
          </div>
          {connection.github?.ownerLogin && <p className="muted">Owned by {connection.github.ownerLogin} on GitHub</p>}
        </div>
        <div className="card-actions">
          {canInstall && (
            <button type="button" className="btn btn-primary btn-small" disabled={installing} onClick={() => void install()}>
              {installing ? "Opening GitHub…" : "Install on GitHub"}
            </button>
          )}
          {connection.canManage && !editing && (
            <button type="button" className="btn btn-small" onClick={() => setEditing(true)}>
              Edit credentials
            </button>
          )}
          {connection.canManage && (
            <ConfirmButton label="Remove" confirmLabel="Remove (the app is not deleted on GitHub)" onConfirm={remove} />
          )}
        </div>
      </div>

      {!connection.webhooksActive && (
        <p className="banner banner-warn" role="alert">
          GitHub cannot reach this server, so pull requests will not trigger reviews and changes are only picked up by
          Sync. Set a public webhook URL on the server.
        </p>
      )}
      {connection.webhookUrl && (
        <p className="mono-small">
          <span className="visually-hidden">Webhook URL: </span>
          {connection.webhookUrl}
        </p>
      )}

      {editing && (
        <EditCredentialsForm
          org={org}
          connection={connection}
          onSaved={async () => {
            setEditing(false);
            setCheckVersion((v) => v + 1);
            await onChanged();
          }}
          onCancel={() => setEditing(false)}
        />
      )}

      <PermissionCheckPanel org={org} connection={connection} version={checkVersion + installations.length} />

      {installations.length === 0 ? (
        <p className="muted">
          Not installed on any account for this organization yet.
          {canInstall ? " Install it to choose which repositories reagent can read." : " Ask an organization admin to install it."}
        </p>
      ) : (
        <ul className="install-list">
          {installations.map((i) => (
            <InstallationRow key={i.id} org={org} installation={i} canManage={canInstall} onChanged={onChanged} onError={onError} />
          ))}
        </ul>
      )}
    </section>
  );
}

/** Splits what a person types into GitHub logins: separated by commas or spaces, with or without "@". */
function parseLogins(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((l) => l.replace(/^@/, ""))
    .filter(Boolean);
}

const DEFAULT_POLL_SECONDS = 60;
const MIN_POLL_SECONDS = 30;
const MAX_POLL_SECONDS = 86400;

/** "45 seconds", "1 minute", "2.5 minutes", "2 hours". */
function formatInterval(seconds: number): string {
  const unit = (n: number, name: string) => `${Number(n.toFixed(1))} ${name}${Number(n.toFixed(1)) === 1 ? "" : "s"}`;
  if (seconds < 60) return unit(seconds, "second");
  if (seconds < 3600) return unit(seconds / 60, "minute");
  return unit(seconds / 3600, "hour");
}

/** The fields shared by connecting a GitHub account and editing a connected one. */
function AccountFields({
  token,
  onToken,
  logins,
  onLogins,
  interval,
  onInterval,
  editing,
}: {
  token: string;
  onToken: (v: string) => void;
  logins: string;
  onLogins: (v: string) => void;
  interval: string;
  onInterval: (v: string) => void;
  editing: boolean;
}) {
  return (
    <>
      <label className="field">
        <span className="field-label">Personal access token</span>
        <input
          type="password"
          value={token}
          onChange={(e) => onToken(e.target.value)}
          required={!editing}
          autoComplete="new-password"
          spellCheck={false}
          placeholder="ghp_…"
        />
        <span className="field-hint">
          A classic token of the account with the <code>public_repo</code> scope, or <code>repo</code> to review private
          repositories it can see. It is stored encrypted and never shown again.
          {editing && " Leave empty to keep the stored one."}
        </span>
      </label>
      <label className="field">
        <span className="field-label">Who may ask for reviews</span>
        <input
          value={logins}
          onChange={(e) => onLogins(e.target.value)}
          spellCheck={false}
          autoCapitalize="none"
          placeholder="your-login, a-colleague"
        />
        <span className="field-hint">
          GitHub logins, separated by commas. Only their comments start a review; the account itself may always ask.
          A review runs the pull request's code on your runner and is posted under the account's name, so name people
          you trust.
        </span>
      </label>
      <label className="field field-narrow">
        <span className="field-label">Check for comments every (seconds)</span>
        <input
          type="number"
          min={MIN_POLL_SECONDS}
          max={MAX_POLL_SECONDS}
          step={1}
          inputMode="numeric"
          value={interval}
          onChange={(e) => onInterval(e.target.value)}
          required
        />
        <span className="field-hint">
          How often GitHub is asked about each repository of this account, and so how long a <code>/review</code>{" "}
          comment can wait. Each repository with new comments costs one request per check against the token's limit
          of 5,000 an hour, which the account shares with everything else that uses it. Raise this if GitHub rate
          limits the token.
        </span>
      </label>
    </>
  );
}

function ConnectAccountForm({
  org,
  onConnected,
  onCancel,
}: {
  org: string;
  onConnected: () => Promise<void>;
  onCancel: () => void;
}) {
  const [token, setToken] = useState("");
  const [logins, setLogins] = useState("");
  const [interval, setIntervalText] = useState(String(DEFAULT_POLL_SECONDS));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await api.connectGitHubUser(org, {
        token: token.trim(),
        triggerLogins: parseLogins(logins),
        pollIntervalSeconds: Number(interval),
      });
      await onConnected();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form form-wide" onSubmit={submit} aria-label="Connect a GitHub account">
      <h2>Connect a GitHub account</h2>
      <p className="muted">
        For repositories where you cannot install a GitHub App, such as an open source project you contribute to.
        reagent reviews as an ordinary GitHub account instead, through its token: your own, or better a separate
        account made for the purpose, so that reviews are visibly not written by you and the token reaches nothing
        else of yours.
      </p>
      <p className="muted">
        GitHub does not tell an account about pull requests the way it tells an app. You add repositories one by one,
        and a review starts when one of the people below comments <code>/review</code> on a pull request, or from the
        Runs page.
      </p>
      {error && <ErrorBanner message={error} />}
      <AccountFields
        token={token}
        onToken={setToken}
        logins={logins}
        onLogins={setLogins}
        interval={interval}
        onInterval={setIntervalText}
        editing={false}
      />
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !token.trim()}>
          {busy ? "Checking with GitHub…" : "Connect account"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** A GitHub account that reviews through a personal access token, on repositories added by hand. */
function AccountCard({
  org,
  connection,
  repositoryCount,
  onChanged,
  onError,
}: {
  org: string;
  connection: Connection;
  repositoryCount: number;
  onChanged: () => Promise<void>;
  onError: (message: string | undefined) => void;
}) {
  const id = connection.id ?? "";
  const login = connection.githubUser?.login || connection.name || "GitHub account";
  const others = (connection.githubUser?.triggerLogins ?? []).filter((l) => l.toLowerCase() !== login.toLowerCase());
  const chosen = connection.githubUser?.pollIntervalSeconds || DEFAULT_POLL_SECONDS;
  const inForce = connection.githubUser?.effectivePollIntervalSeconds || chosen;
  const limitedAt = connection.githubUser?.rateLimitedAt;
  const pausedUntil = connection.githubUser?.pollingPausedUntil;
  const [editing, setEditing] = useState(false);
  const [token, setToken] = useState("");
  const [logins, setLogins] = useState("");
  const [interval, setIntervalText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  function startEditing() {
    setToken("");
    setLogins(others.join(", "));
    // What is in force is the better starting point: after a rate limit, the chosen value was too fast.
    setIntervalText(String(inForce));
    setError(undefined);
    setEditing(true);
  }

  async function save(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(undefined);
    try {
      await api.updateGitHubUser(org, id, {
        token: token.trim(),
        triggerLogins: parseLogins(logins),
        pollIntervalSeconds: Number(interval),
      });
      setEditing(false);
      await onChanged();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  /** Makes the interval the server slowed down to the connection's own setting. */
  async function adopt() {
    setBusy(true);
    onError(undefined);
    try {
      await api.updateGitHubUser(org, id, { token: "", triggerLogins: others, pollIntervalSeconds: inForce });
      await onChanged();
    } catch (err) {
      onError(`Could not change the interval of ${login}: ${errorMessage(err)}`);
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    onError(undefined);
    try {
      await api.deleteConnection(org, id);
      await onChanged();
    } catch (err) {
      onError(`Could not remove ${login}: ${errorMessage(err)}`);
    }
  }

  return (
    <section className="panel" aria-label={login}>
      <div className="card-head">
        <div>
          <div className="card-title">
            <h2>
              {connection.githubUser?.htmlUrl ? (
                <a href={connection.githubUser.htmlUrl} target="_blank" rel="noreferrer">
                  {login}
                </a>
              ) : (
                login
              )}
            </h2>
            <span className="badge badge-plain badge-offline">GitHub account</span>
          </div>
          <p className="muted">
            Reviews are posted as {login}, on {repositoryCount} {repositoryCount === 1 ? "repository" : "repositories"}{" "}
            added by hand.
          </p>
        </div>
        <div className="card-actions">
          <Link className="btn btn-primary btn-small" to={`/orgs/${encodeURIComponent(org)}/repositories`}>
            Add repositories
          </Link>
          {connection.canManage && !editing && (
            <button type="button" className="btn btn-small" onClick={startEditing}>
              Edit
            </button>
          )}
          {connection.canManage && (
            <ConfirmButton label="Remove" confirmLabel="Remove (with its repositories and their runs)" onConfirm={remove} />
          )}
        </div>
      </div>

      {limitedAt && (
        <div className="banner banner-warn" role="alert">
          <p>
            <strong>GitHub rate limited this account's token {timeAgo(limitedAt)}.</strong>{" "}
            {inForce > chosen ? (
              <>
                reagent slowed down by itself and now checks every {formatInterval(inForce)} instead of every{" "}
                {formatInterval(chosen)}. It doubles the interval each time GitHub refuses, so this is the first
                value that {pausedUntil ? "may hold" : "held"}.
              </>
            ) : (
              <>It already checks only every {formatInterval(chosen)}, the slowest reagent goes by itself.</>
            )}{" "}
            {pausedUntil && <>Checking is stopped until {formatDateTime(pausedUntil)}, when GitHub lifts the limit. </>}
            The limit is shared with everything else that uses the account, so the cause may lie elsewhere.
          </p>
          {connection.canManage && inForce > chosen && !editing && (
            <div className="card-actions">
              <button type="button" className="btn btn-small btn-primary" disabled={busy} onClick={() => void adopt()}>
                {busy ? "Saving…" : `Set the interval to ${formatInterval(inForce)}`}
              </button>
              <button type="button" className="btn btn-small" onClick={startEditing}>
                Choose another
              </button>
            </div>
          )}
        </div>
      )}

      {editing ? (
        <form className="form form-wide" onSubmit={save} aria-label={`Edit ${login}`}>
          {error && <ErrorBanner message={error} />}
          <AccountFields
            token={token}
            onToken={setToken}
            logins={logins}
            onLogins={setLogins}
            interval={interval}
            onInterval={setIntervalText}
            editing
          />
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={busy}>
              {busy ? "Saving…" : "Save"}
            </button>
            <button type="button" className="btn" onClick={() => setEditing(false)} disabled={busy}>
              Cancel
            </button>
          </div>
        </form>
      ) : (
        <>
          <p>
            A review starts when {[login, ...others].join(" or ")} comments{" "}
            <code>/review</code> or <code>@{login} review</code> on a pull request in one of those repositories. Anyone
            else's are ignored.
          </p>
          <p className="muted">
            GitHub is asked about each repository every {formatInterval(inForce)}, so a review starts up to that long
            after the comment. What was found is listed under the deliveries below.
          </p>
        </>
      )}
    </section>
  );
}

function Deliveries({ org }: { org: string }) {
  const deliveries = useLoad(`deliveries:${org}`, () => api.listWebhookDeliveries(org), 5000);
  const list: WebhookDelivery[] = deliveries.data ?? [];

  return (
    <section aria-labelledby="deliveries-title">
      <h2 id="deliveries-title" className="section-title">
        Recent deliveries
      </h2>
      {deliveries.error && <ErrorBanner message={deliveries.error} onRetry={() => void deliveries.reload()} />}
      {deliveries.loading ? (
        <Loading label="Loading deliveries" />
      ) : list.length === 0 ? (
        !deliveries.error && (
          <p className="empty-inline">
            No deliveries yet. Open or update a pull request in a connected repository to see events arrive. Review
            commands found in the repositories of a GitHub account are listed here too.
          </p>
        )
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Received</th>
                <th scope="col">Event</th>
                <th scope="col">Action</th>
                <th scope="col">Repository</th>
                <th scope="col">Status</th>
                <th scope="col">Detail</th>
              </tr>
            </thead>
            <tbody>
              {list.map((d) => (
                <tr key={d.id}>
                  <td title={formatDateTime(d.receivedAt, "")}>{timeAgo(d.receivedAt, "—")}</td>
                  <td>
                    <code>{d.event}</code>
                  </td>
                  <td>{d.action || <span className="muted">—</span>}</td>
                  <td>{d.repository || <span className="muted">—</span>}</td>
                  <td>
                    <DeliveryBadge status={d.status} />
                  </td>
                  <td className="wrap">{d.detail || <span className="muted">—</span>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

export function GitHubApps() {
  const org = useOrg();
  const canInstall = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const flash = useFlash(FLASH_KEYS);

  const connections = useLoad(`connections:${org.slug}`, () => api.listConnections(org.slug));
  const installations = useLoad(`installations:${org.slug}`, () => api.listInstallations(org.slug));
  const repositories = useLoad(`apps-repositories:${org.slug}`, () => api.listRepositories(org.slug));

  // Keyed by org so an open form does not follow the user to another organization.
  const [creating, setCreating] = useState<string>();
  const [connecting, setConnecting] = useState<string>();
  const [addingAccount, setAddingAccount] = useState<string>();
  const [connected, setConnected] = useState<"app" | "account">();
  const [actionError, setActionError] = useState<string>();

  const list = connections.data?.connections ?? [];
  const scopes: ConnectionScope[] = [];
  if (connections.data?.canCreateInstanceConnection) scopes.push("CONNECTION_SCOPE_INSTANCE");
  if (connections.data?.canCreateOrgConnection) scopes.push("CONNECTION_SCOPE_ORG");
  // An account always belongs to the organization, so it takes an owner, not an instance administrator.
  const canAddAccount = !!connections.data?.canCreateOrgConnection;
  const showAccount = addingAccount === org.slug && canAddAccount;
  const showConnect = connecting === org.slug && scopes.length > 0 && !showAccount;
  const showForm = creating === org.slug && scopes.length > 0 && !showConnect && !showAccount;
  const formOpen = showForm || showConnect || showAccount;

  async function reloadAll() {
    await Promise.all([connections.reload(), installations.reload(), repositories.reload()]);
  }

  function open(form: "create" | "connect" | "account") {
    setConnected(undefined);
    setCreating(form === "create" ? org.slug : undefined);
    setConnecting(form === "connect" ? org.slug : undefined);
    setAddingAccount(form === "account" ? org.slug : undefined);
  }

  /** How many repositories were added by hand to an account, found through its stand-in installation. */
  function repositoryCount(connectionId: string | undefined): number {
    const ids = new Set((installations.data ?? []).filter((i) => i.connectionId === connectionId).map((i) => i.id));
    return (repositories.data ?? []).filter((r) => ids.has(r.installationId)).length;
  }

  const createButton = !formOpen && (scopes.length > 0 || canAddAccount) && (
    <>
      {scopes.length > 0 && (
        <>
          <button type="button" className="btn btn-primary" onClick={() => open("create")}>
            Create GitHub App
          </button>
          <button type="button" className="btn" onClick={() => open("connect")}>
            Connect existing app
          </button>
        </>
      )}
      {canAddAccount && (
        <button type="button" className="btn" onClick={() => open("account")}>
          Connect a GitHub account
        </button>
      )}
    </>
  );

  const loading = connections.loading || installations.loading;
  const loadError = connections.error ?? installations.error;

  return (
    <>
      <PageHeader
        title="GitHub Apps"
        description="How reagent gets access to repositories and hears about pull requests: a GitHub App, or a GitHub account where no app can be installed."
        actions={list.length > 0 ? createButton : undefined}
      />

      {flash.created !== undefined && (
        <p className="banner banner-ok" role="status">
          GitHub App created. Install it on an account to give reagent access to repositories.
        </p>
      )}
      {flash.error && <ErrorBanner message={flash.error} />}
      {actionError && <ErrorBanner message={actionError} />}
      {loadError && <ErrorBanner message={loadError} onRetry={() => void reloadAll()} />}

      {connected === "app" && (
        <p className="banner banner-ok" role="status">
          GitHub App connected. Install it on an account to give reagent access to repositories.
        </p>
      )}
      {connected === "account" && (
        <p className="banner banner-ok" role="status">
          GitHub account connected. Add the repositories it should review on the{" "}
          <Link to={`/orgs/${encodeURIComponent(org.slug)}/repositories`}>Repositories</Link> page.
        </p>
      )}

      {showForm && <CreateAppForm org={org.slug} scopes={scopes} onCancel={() => setCreating(undefined)} />}
      {showConnect && (
        <ConnectAppForm
          org={org.slug}
          scopes={scopes}
          requirements={connections.data?.githubRequirements}
          onConnected={async () => {
            setConnecting(undefined);
            setConnected("app");
            await reloadAll();
          }}
          onCancel={() => setConnecting(undefined)}
        />
      )}
      {showAccount && (
        <ConnectAccountForm
          org={org.slug}
          onConnected={async () => {
            setAddingAccount(undefined);
            setConnected("account");
            await reloadAll();
          }}
          onCancel={() => setAddingAccount(undefined)}
        />
      )}

      {loading ? (
        <Loading label="Loading GitHub Apps" />
      ) : list.length === 0 && !connections.error ? (
        !formOpen && (
          <div className="empty">
            <h2>No GitHub App yet</h2>
            <p className="muted">
              reagent reaches GitHub through a GitHub App: it is what you install on an account to choose which
              repositories can be reviewed, and what GitHub notifies when a pull request changes. Reviews are posted
              under the app's name.
            </p>
            <p className="muted">
              For repositories where you cannot install an app, connect a GitHub account instead: reagent then reviews
              as that account, on repositories you add by hand.
            </p>
            {createButton ? (
              <div className="form-actions">{createButton}</div>
            ) : (
              <p className="muted">An organization owner or an instance administrator needs to set this up.</p>
            )}
          </div>
        )
      ) : (
        <div className="stack">
          {list.map((c) =>
            c.githubUser ? (
              <AccountCard
                key={c.id}
                org={org.slug}
                connection={c}
                repositoryCount={repositoryCount(c.id)}
                onChanged={reloadAll}
                onError={setActionError}
              />
            ) : (
              <ConnectionCard
                key={c.id}
                org={org.slug}
                connection={c}
                installations={(installations.data ?? []).filter((i) => i.connectionId === c.id)}
                canInstall={canInstall}
                onChanged={reloadAll}
                onError={setActionError}
              />
            ),
          )}
        </div>
      )}

      <Deliveries org={org.slug} />
    </>
  );
}
