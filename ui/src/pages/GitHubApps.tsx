import { useState, type FormEvent, type ReactNode } from "react";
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
import { searchMatcher, useTableFilter } from "../components/filter";
import { formatDateTime, timeAgo } from "../lib/time";
import { useFlash } from "../lib/useFlash";
import { useLoad, type Loaded } from "../lib/useLoad";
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
          ? "Shared by everyone on this instance."
          : `Only for ${org}.`}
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
          The .pem file from "Generate a private key" in the app's settings. {keep}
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
          The app's webhook secret. Without it, pull requests do not trigger reviews. {keep}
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
        For an app you already have. Credentials are checked with GitHub, stored encrypted and never shown again.
      </p>
      {error && <ErrorBanner message={error} />}

      <fieldset className="form-section">
        <legend>1. Set the app up on GitHub</legend>
        <p className="muted">In the app's settings on GitHub:</p>
        {requirements?.callbackUrl && <CopyBlock label="Callback URL" value={requirements.callbackUrl} />}
        <p className="muted">
          Switch on <strong>Request user authorization (OAuth) during installation</strong>.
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
            This server has no public webhook URL. Leave the app's webhook off and start reviews by hand.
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
        For after you rotate a key or secret on GitHub. Saving also refreshes the app's name and owner.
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

/** A sentence from the server, with what it put between ** set in bold. */
function Emphasized({ text }: { text: string }) {
  return <>{text.split("**").map((part, i) => (i % 2 === 1 ? <strong key={i}>{part}</strong> : part))}</>;
}

/** What GitHub says the app may do, against what reviews need. */
function PermissionCheckPanel({ check }: { check: Loaded<ConnectionCheck> }) {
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
          Permissions and events are complete.
        </p>
      ) : (
        <div className="banner banner-warn" role="alert">
          <strong>Fix on GitHub</strong>
          {data.settingsUrl && (
            <p>
              Open <strong>App permissions on GitHub</strong> below, make these changes, and save. Then come back and
              press <strong>Check again</strong>.
            </p>
          )}
          <ul>
            {problems.map((p) => (
              <li key={p}>
                <Emphasized text={p} />
              </li>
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
  const [appName, setAppName] = useState(`faros-${org}`);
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
        You confirm on GitHub, which creates the app with the permissions it needs.
      </p>
      {error && <ErrorBanner message={error} />}

      <ScopeChoice org={org} scopes={scopes} scope={scope} onChange={setScope} />

      <label className="field">
        <span className="field-label">App name</span>
        <input value={appName} onChange={(e) => setAppName(e.target.value)} required spellCheck={false} maxLength={34} />
        <span className="field-hint">
          Must be unique across GitHub. You can change it on the next screen.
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
          Empty for your personal account. The app is public on GitHub, but installing it elsewhere gives nobody
          access to reviews here.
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

/** A row's status: a lantern and a word, with a quieter line under it that says why. */
interface RowStatus {
  label: string;
  className: string;
  detail?: string;
}

function StatusCell({ status }: { status: RowStatus }) {
  return (
    <div className="status-cell">
      <span className={`badge ${status.className}`}>{status.label}</span>
      {status.detail && <span className="status-detail">{status.detail}</span>}
    </div>
  );
}

/** The first of a list as a chip, and how many more there are. */
function OverflowChips({ items }: { items: string[] }) {
  if (items.length === 0) return null;
  return (
    <span className="chips">
      <span className="chip">{items[0]}</span>
      {items.length > 1 && (
        <span className="chip chip-more" title={items.slice(1).join(", ")}>
          +{items.length - 1}
        </span>
      )}
    </span>
  );
}

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

/**
 * One connection in the list: a row that opens in place to show what can be
 * done with it. The row is a group of its own, so the open part stays with it.
 */
function ListRow({
  label,
  open,
  onToggle,
  cells,
  children,
}: {
  label: string;
  open: boolean;
  onToggle: () => void;
  cells: ReactNode;
  children: ReactNode;
}) {
  return (
    <tbody className={open ? "list-group list-group-open" : "list-group"}>
      <tr className="list-row" onClick={onToggle}>
        {cells}
        <td className="list-toggle">
          <button
            type="button"
            className="row-toggle"
            aria-expanded={open}
            aria-label={`${open ? "Hide" : "Show"} ${label}`}
            onClick={(e) => {
              e.stopPropagation();
              onToggle();
            }}
          >
            <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" focusable="false">
              <path d="M4 6l4 4 4-4" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          </button>
        </td>
      </tr>
      {open && (
        <tr className="list-detail">
          <td colSpan={4}>
            <div className="row-detail">{children}</div>
          </td>
        </tr>
      )}
    </tbody>
  );
}

function appStatus(connection: Connection, installations: Installation[], check: Loaded<ConnectionCheck>): RowStatus {
  if (check.loading) return { label: "Checking", className: "badge-offline", detail: "Asking GitHub" };
  const problems = check.data?.problems ?? [];
  if (problems.length > 0) {
    return { label: "Needs fixes", className: "badge-warn", detail: `${plural(problems.length, "change", "changes")} on GitHub` };
  }
  if (!connection.webhooksActive) {
    return { label: "Webhooks off", className: "badge-warn", detail: "Pull requests do not start reviews" };
  }
  if (installations.length === 0) return { label: "Not installed", className: "badge-pending", detail: "Install it on an account" };
  const suspended = installations.filter((i) => i.suspended).map((i) => i.accountName || "an account");
  if (suspended.length === installations.length) return { label: "Suspended", className: "badge-warn", detail: "On every account" };
  if (!check.data) return { label: "Unchecked", className: "badge-pending", detail: "Permissions could not be checked" };
  return {
    label: "Ready",
    className: "badge-online",
    detail: suspended.length > 0 ? `Suspended on ${suspended.join(", ")}` : "Permissions complete",
  };
}

function ConnectionRow({
  org,
  connection,
  installations,
  canInstall,
  open,
  onToggle,
  onChanged,
  onError,
}: {
  org: string;
  connection: Connection;
  installations: Installation[];
  canInstall: boolean;
  open: boolean;
  onToggle: () => void;
  onChanged: () => Promise<void>;
  onError: (message: string | undefined) => void;
}) {
  const [installing, setInstalling] = useState(false);
  const [editing, setEditing] = useState(false);
  const [checkVersion, setCheckVersion] = useState(0);
  const id = connection.id ?? "";
  const name = connection.name || connection.github?.slug || "GitHub App";
  // The version changes when credentials are saved or installations change, which reruns the check.
  const version = checkVersion + installations.length;
  const check = useLoad<ConnectionCheck>(`check:${org}:${id}:${version}`, () => api.checkConnection(org, id));
  const status = appStatus(connection, installations, check);
  const repositories = installations.reduce((n, i) => n + (i.repositoryCount ?? 0), 0);
  const owner = connection.scope === "CONNECTION_SCOPE_INSTANCE" ? "shared by this instance" : "owned by this organization";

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
    <ListRow
      label={name}
      open={open}
      onToggle={onToggle}
      cells={
        <>
          <th scope="row">
            <div className="cell-stack">
              <span className="cell-title">{name}</span>
              <span className="cell-sub">GitHub App, {owner}</span>
            </div>
          </th>
          <td>
            <StatusCell status={status} />
          </td>
          <td>
            {installations.length === 0 ? (
              <span className="muted">Nowhere yet</span>
            ) : (
              <div className="cell-stack">
                <span>
                  {plural(installations.length, "account", "accounts")} · {plural(repositories, "repository", "repositories")}
                </span>
                <OverflowChips items={installations.map((i) => i.accountName || "unknown")} />
              </div>
            )}
          </td>
        </>
      }
    >
      <div className="row-detail-head">
        <dl className="facts facts-compact">
          <div>
            <dt>Owner on GitHub</dt>
            <dd>{connection.github?.ownerLogin || "—"}</dd>
          </div>
          <div>
            <dt>Who can use it</dt>
            <dd>{connection.scope === "CONNECTION_SCOPE_INSTANCE" ? "Everyone on this instance" : `Only ${org}`}</dd>
          </div>
          {connection.webhookUrl && (
            <div>
              <dt>Webhook URL</dt>
              <dd className="mono-small">{connection.webhookUrl}</dd>
            </div>
          )}
        </dl>
        <div className="card-actions">
          {canInstall && (
            <button type="button" className="btn btn-primary btn-small" disabled={installing} onClick={() => void install()}>
              {installing ? "Opening GitHub…" : "Install on GitHub"}
            </button>
          )}
          {connection.github?.htmlUrl && (
            <a className="btn btn-small" href={connection.github.htmlUrl} target="_blank" rel="noreferrer">
              Open on GitHub
            </a>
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
          GitHub cannot reach this server, so pull requests do not trigger reviews. Set a public webhook URL on the
          server.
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

      <PermissionCheckPanel check={check} />

      <div className="stack-small">
        <h3 className="detail-title">Installations</h3>
        {installations.length === 0 ? (
          <p className="muted">
            Not installed on any account yet.
            {canInstall ? "" : " Ask an admin to install it."}
          </p>
        ) : (
          <ul className="install-list">
            {installations.map((i) => (
              <InstallationRow key={i.id} org={org} installation={i} canManage={canInstall} onChanged={onChanged} onError={onError} />
            ))}
          </ul>
        )}
      </div>
    </ListRow>
  );
}

/** Splits what a person types into GitHub logins: separated by commas or spaces, with or without "@". */
function parseLogins(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((l) => l.replace(/^@/, ""))
    .filter(Boolean);
}

/** Label names, comma separated: unlike logins, they can contain spaces. */
function parseLabels(text: string): string[] {
  return text
    .split(",")
    .map((l) => l.trim())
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
  labels,
  onLabels,
  interval,
  onInterval,
  editing,
}: {
  token: string;
  onToken: (v: string) => void;
  logins: string;
  onLogins: (v: string) => void;
  labels: string;
  onLabels: (v: string) => void;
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
          A classic token with <code>public_repo</code>, or <code>repo</code> for private repositories. Stored
          encrypted and never shown again.
          {editing && " Empty keeps the stored one."}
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
          GitHub logins, comma separated. The account itself may always ask. Reviews run pull request code on your
          runner and post under this account, so name people you trust.
        </span>
      </label>
      <label className="field">
        <span className="field-label">Labels that start a review</span>
        <input
          value={labels}
          onChange={(e) => onLabels(e.target.value)}
          spellCheck={false}
          autoCapitalize="none"
          placeholder="ai-review"
        />
        <span className="field-hint">
          Comma separated, optional. One review each time someone named above puts the label on a pull request. If a
          bot applies labels for people, name the bot above; then anyone who can use it can start a review.
        </span>
      </label>
      <label className="field field-narrow">
        <span className="field-label">Check for requests every (seconds)</span>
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
          How long a <code>/review</code> comment or a label can wait. Raise it if GitHub rate limits the token.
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
  const [labels, setLabels] = useState("");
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
        triggerLabels: parseLabels(labels),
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
        For repositories where you cannot install an app, such as an upstream project. faros reviews as this
        account, so a separate account is better than your own.
      </p>
      <p className="muted">
        You add repositories by hand. Reviews start on a <code>/review</code> comment, on a label you choose, or from
        the Runs page.
      </p>
      {error && <ErrorBanner message={error} />}
      <AccountFields
        token={token}
        onToken={setToken}
        logins={logins}
        onLogins={setLogins}
        labels={labels}
        onLabels={setLabels}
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
function AccountRow({
  org,
  connection,
  repositories,
  open,
  onToggle,
  onChanged,
  onError,
}: {
  org: string;
  connection: Connection;
  repositories: string[];
  open: boolean;
  onToggle: () => void;
  onChanged: () => Promise<void>;
  onError: (message: string | undefined) => void;
}) {
  const id = connection.id ?? "";
  const login = connection.githubUser?.login || connection.name || "GitHub account";
  const others = (connection.githubUser?.triggerLogins ?? []).filter((l) => l.toLowerCase() !== login.toLowerCase());
  const triggerLabels = connection.githubUser?.triggerLabels ?? [];
  const chosen = connection.githubUser?.pollIntervalSeconds || DEFAULT_POLL_SECONDS;
  const inForce = connection.githubUser?.effectivePollIntervalSeconds || chosen;
  const limitedAt = connection.githubUser?.rateLimitedAt;
  const pausedUntil = connection.githubUser?.pollingPausedUntil;
  const paused = !!pausedUntil && new Date(pausedUntil).getTime() > Date.now();
  const [editing, setEditing] = useState(false);
  const [token, setToken] = useState("");
  const [logins, setLogins] = useState("");
  const [labels, setLabels] = useState("");
  const [interval, setIntervalText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const status: RowStatus = paused
    ? { label: "Paused", className: "badge-warn", detail: `Rate limited, until ${formatDateTime(pausedUntil)}` }
    : limitedAt
      ? { label: "Rate limited", className: "badge-warn", detail: `${timeAgo(limitedAt)}, checks every ${formatInterval(inForce)}` }
      : repositories.length === 0
        ? { label: "No repositories", className: "badge-pending", detail: "Add them by hand" }
        : { label: "Watching", className: "badge-online", detail: `Checks every ${formatInterval(inForce)}` };

  function startEditing() {
    setToken("");
    setLogins(others.join(", "));
    setLabels(triggerLabels.join(", "));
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
        triggerLabels: parseLabels(labels),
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
      await api.updateGitHubUser(org, id, {
        token: "",
        triggerLogins: others,
        triggerLabels,
        pollIntervalSeconds: inForce,
      });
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
    <ListRow
      label={login}
      open={open}
      onToggle={onToggle}
      cells={
        <>
          <th scope="row">
            <div className="cell-stack">
              <span className="cell-title">{login}</span>
              <span className="cell-sub">GitHub account, reviews posted as {login}</span>
            </div>
          </th>
          <td>
            <StatusCell status={status} />
          </td>
          <td>
            {repositories.length === 0 ? (
              <span className="muted">No repositories</span>
            ) : (
              <div className="cell-stack">
                <span>{plural(repositories.length, "repository", "repositories")} added by hand</span>
                <OverflowChips items={repositories} />
              </div>
            )}
          </td>
        </>
      }
    >
      <div className="row-detail-head">
        <dl className="facts facts-compact">
          <div>
            <dt>Who may ask for reviews</dt>
            <dd>{[login, ...others].join(", ")}</dd>
          </div>
          <div>
            <dt>Labels that start a review</dt>
            <dd>{triggerLabels.length > 0 ? triggerLabels.join(", ") : "None"}</dd>
          </div>
          <div>
            <dt>Checks for requests</dt>
            <dd>Every {formatInterval(inForce)}</dd>
          </div>
        </dl>
        <div className="card-actions">
          <Link className="btn btn-primary btn-small" to={`/orgs/${encodeURIComponent(org)}/repositories`}>
            Add repositories
          </Link>
          {connection.githubUser?.htmlUrl && (
            <a className="btn btn-small" href={connection.githubUser.htmlUrl} target="_blank" rel="noreferrer">
              Open on GitHub
            </a>
          )}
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
                It now checks every {formatInterval(inForce)} instead of every {formatInterval(chosen)}.
              </>
            ) : (
              <>It already checks only every {formatInterval(chosen)}.</>
            )}{" "}
            {pausedUntil && <>Paused until {formatDateTime(pausedUntil)}. </>}
            Other tools using the account share the limit.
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
            labels={labels}
            onLabels={setLabels}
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
        <p>
          Reviews start when {[login, ...others].join(" or ")} comments <code>/review</code> or{" "}
          <code>@{login} review</code>
          {triggerLabels.length > 0 && <>, or puts the label {triggerLabels.join(" or ")} on a pull request</>}.
        </p>
      )}
    </ListRow>
  );
}

function Deliveries({ org }: { org: string }) {
  const deliveries = useLoad(`deliveries:${org}`, () => api.listWebhookDeliveries(org), 5000);
  const list: WebhookDelivery[] = deliveries.data ?? [];
  const filter = useTableFilter(list, {
    noun: "deliveries",
    text: (d) => [d.event, d.action, d.repository, d.detail],
    facets: [
      {
        key: "delivery",
        label: "Status",
        options: Object.entries(DELIVERY_STATUS).map(([value, s]) => ({
          value,
          label: s.label,
          test: (d) => d.status === value,
        })),
      },
    ],
  });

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
            No deliveries yet. Events from GitHub and review commands show up here.
          </p>
        )
      ) : (
        <>
          {filter.bar}
          {filter.rows.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap list-wrap">
              <table className="list-table">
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
                  {filter.rows.map((d) => (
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
        </>
      )}
    </section>
  );
}

type ConnectionKind = "all" | "apps" | "accounts";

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
  const [query, setQuery] = useState("");
  const [kind, setKind] = useState<ConnectionKind>("all");
  // Rows the user opened or closed; the rest follow the default.
  const [toggled, setToggled] = useState<Record<string, boolean>>({});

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

  function installationsOf(connectionId: string | undefined): Installation[] {
    return (installations.data ?? []).filter((i) => i.connectionId === connectionId);
  }

  /** The repositories added by hand to an account, found through its stand-in installation. */
  function repositoriesOf(connectionId: string | undefined): string[] {
    const ids = new Set(installationsOf(connectionId).map((i) => i.id));
    return (repositories.data ?? []).filter((r) => ids.has(r.installationId)).map((r) => r.fullName || "unknown");
  }

  const apps = list.filter((c) => !c.githubUser);
  const accounts = list.filter((c) => c.githubUser);
  const matches = searchMatcher(query);
  const shown = list.filter(
    (c) =>
      (kind === "all" || (kind === "accounts") === !!c.githubUser) &&
      matches([
        c.name,
        c.github?.slug,
        c.github?.ownerLogin,
        c.githubUser?.login,
        ...installationsOf(c.id).map((i) => i.accountName),
      ]),
  );
  // A single connection is open from the start: there is nothing else to choose.
  const isOpen = (id: string | undefined) => toggled[id ?? ""] ?? list.length === 1;
  const toggle = (id: string | undefined) => setToggled((t) => ({ ...t, [id ?? ""]: !isOpen(id) }));

  const summary = [
    apps.length > 0 && plural(apps.length, "app", "apps"),
    accounts.length > 0 && plural(accounts.length, "account", "accounts"),
    plural((installations.data ?? []).filter((i) => apps.some((a) => a.id === i.connectionId)).length, "installation", "installations"),
    plural((repositories.data ?? []).length, "repository", "repositories"),
  ]
    .filter(Boolean)
    .join(" · ");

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
        description={
          list.length > 0 ? summary : "How faros reaches GitHub: an app, or an account where no app can be installed."
        }
        actions={list.length > 0 ? createButton : undefined}
      />

      {flash.created !== undefined && (
        <p className="banner banner-ok" role="status">
          GitHub App created. Install it on an account next.
        </p>
      )}
      {flash.error && <ErrorBanner message={flash.error} />}
      {actionError && <ErrorBanner message={actionError} />}
      {loadError && <ErrorBanner message={loadError} onRetry={() => void reloadAll()} />}

      {connected === "app" && (
        <p className="banner banner-ok" role="status">
          GitHub App connected. Install it on an account next.
        </p>
      )}
      {connected === "account" && (
        <p className="banner banner-ok" role="status">
          GitHub account connected. Add its{" "}
          <Link to={`/orgs/${encodeURIComponent(org.slug)}/repositories`}>repositories</Link> next.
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
              Install an app on an account to choose which repositories are reviewed. Reviews are posted under its
              name.
            </p>
            <p className="muted">
              Where you cannot install an app, connect a GitHub account instead.
            </p>
            {createButton ? (
              <div className="form-actions">{createButton}</div>
            ) : (
              <p className="muted">An owner or instance administrator has to set this up.</p>
            )}
          </div>
        )
      ) : (
        <section aria-label="Connections" className="list-section">
          {list.length > 1 && (
            <div className="list-toolbar" role="search" aria-label="Filter connections">
              <label className="search-field">
                <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
                  <circle cx="7" cy="7" r="4.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
                  <path d="M10.5 10.5 14 14" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
                </svg>
                <span className="visually-hidden">Search connections</span>
                <input type="search" value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search" spellCheck={false} />
              </label>
              {apps.length > 0 && accounts.length > 0 && (
                <div className="segmented" role="group" aria-label="Kind">
                  {(
                    [
                      ["all", "All", list.length],
                      ["apps", "Apps", apps.length],
                      ["accounts", "Accounts", accounts.length],
                    ] as const
                  ).map(([value, label, count]) => (
                    <button key={value} type="button" aria-pressed={kind === value} onClick={() => setKind(value)}>
                      {label} <span className="segmented-count">{count}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
          {shown.length === 0 ? (
            <p className="empty-inline">No connections match.</p>
          ) : (
            <div className="table-wrap list-wrap">
              <table className="list-table">
                <thead>
                  <tr>
                    <th scope="col">Connection</th>
                    <th scope="col">Status</th>
                    <th scope="col">Installed on</th>
                    <th scope="col">
                      <span className="visually-hidden">Details</span>
                    </th>
                  </tr>
                </thead>
                {shown.map((c) =>
                  c.githubUser ? (
                    <AccountRow
                      key={c.id}
                      org={org.slug}
                      connection={c}
                      repositories={repositoriesOf(c.id)}
                      open={isOpen(c.id)}
                      onToggle={() => toggle(c.id)}
                      onChanged={reloadAll}
                      onError={setActionError}
                    />
                  ) : (
                    <ConnectionRow
                      key={c.id}
                      org={org.slug}
                      connection={c}
                      installations={installationsOf(c.id)}
                      canInstall={canInstall}
                      open={isOpen(c.id)}
                      onToggle={() => toggle(c.id)}
                      onChanged={reloadAll}
                      onError={setActionError}
                    />
                  ),
                )}
              </table>
            </div>
          )}
        </section>
      )}

      <Deliveries org={org.slug} />
    </>
  );
}
