import { useState, type FormEvent } from "react";
import { api, type ModelCredential, type ModelCredentialAuthScheme, type ModelCredentialBody } from "../api";
import { errorMessage } from "../api/client";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const DEFAULT_ENDPOINT = "Anthropic API (default endpoint)";

function schemeLabel(scheme: ModelCredentialAuthScheme | undefined): string {
  return scheme === "AUTH_SCHEME_BEARER" ? "Bearer token" : "API key";
}

function usedBy(count: number | undefined): string {
  const n = count ?? 0;
  if (n === 0) return "not used by any rule";
  return `used by ${n} ${n === 1 ? "rule" : "rules"}`;
}

/** The fields UpdateModelCredential replaces, with the secret left empty so the stored one is kept. */
function bodyOf(c: ModelCredential): ModelCredentialBody {
  return {
    name: c.name ?? "",
    baseUrl: c.baseUrl ?? "",
    authScheme: c.authScheme === "AUTH_SCHEME_BEARER" ? "AUTH_SCHEME_BEARER" : "AUTH_SCHEME_API_KEY",
    model: c.model ?? "",
    secret: "",
    isDefault: !!c.isDefault,
  };
}

function CredentialForm({
  org,
  credential,
  onSaved,
  onCancel,
}: {
  org: string;
  /** The credential being edited, or undefined when adding one. */
  credential: ModelCredential | undefined;
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const initial = credential ? bodyOf(credential) : undefined;
  const [name, setName] = useState(initial?.name ?? "");
  const [baseUrl, setBaseUrl] = useState(initial?.baseUrl ?? "");
  const [authScheme, setAuthScheme] = useState<ModelCredentialAuthScheme>(initial?.authScheme ?? "AUTH_SCHEME_API_KEY");
  const [model, setModel] = useState(initial?.model ?? "");
  const [secret, setSecret] = useState("");
  const [isDefault, setIsDefault] = useState(initial?.isDefault ?? false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const valid = name.trim() !== "" && (credential !== undefined || secret !== "");
  const plainHttp = /^http:\/\//i.test(baseUrl.trim());

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    const body: ModelCredentialBody = {
      name: name.trim(),
      baseUrl: baseUrl.trim(),
      authScheme,
      model: model.trim(),
      secret,
      isDefault,
    };
    try {
      if (credential?.id) await api.updateModelCredential(org, credential.id, body);
      else await api.createModelCredential(org, body);
      // The key has been handed over; do not keep it in memory any longer.
      setSecret("");
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form
      className="panel form form-wide"
      onSubmit={submit}
      autoComplete="off"
      aria-label={credential ? `Edit credential ${credential.name}` : "Add credential"}
    >
      <h2>{credential ? `Edit ${credential.name}` : "Add credential"}</h2>
      {error && <ErrorBanner message={error} />}
      <label className="field">
        <span className="field-label">Name</span>
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Company gateway" required autoFocus />
      </label>
      <label className="field">
        <span className="field-label">Base URL</span>
        <input
          type="url"
          value={baseUrl}
          onChange={(e) => setBaseUrl(e.target.value)}
          placeholder="https://api.anthropic.com"
          autoCapitalize="none"
          spellCheck={false}
        />
        <span className="field-hint">Leave empty for the Anthropic API, or enter your gateway's URL.</span>
      </label>
      {plainHttp && (
        <div className="banner banner-warn" role="status">
          This URL is plain http, so the key would travel unencrypted between the runner and the endpoint.
        </div>
      )}
      <fieldset className="field">
        <legend className="field-label">How the key is sent</legend>
        <label className="choice">
          <input
            type="radio"
            name="auth-scheme"
            checked={authScheme === "AUTH_SCHEME_API_KEY"}
            onChange={() => setAuthScheme("AUTH_SCHEME_API_KEY")}
          />
          <span>
            API key <span className="muted">— for the Anthropic API</span>
          </span>
        </label>
        <label className="choice">
          <input
            type="radio"
            name="auth-scheme"
            checked={authScheme === "AUTH_SCHEME_BEARER"}
            onChange={() => setAuthScheme("AUTH_SCHEME_BEARER")}
          />
          <span>
            Bearer token <span className="muted">— for most gateways</span>
          </span>
        </label>
      </fieldset>
      <label className="field">
        <span className="field-label">Model</span>
        <input
          value={model}
          onChange={(e) => setModel(e.target.value)}
          placeholder="Harness default"
          autoCapitalize="none"
          spellCheck={false}
        />
        <span className="field-hint">Leave empty for the harness's default model.</span>
      </label>
      <label className="field">
        <span className="field-label">{authScheme === "AUTH_SCHEME_BEARER" ? "Token" : "Key"}</span>
        <input
          type="password"
          value={secret}
          onChange={(e) => setSecret(e.target.value)}
          autoComplete="off"
          spellCheck={false}
          placeholder={credential ? "Leave empty to keep the current key" : undefined}
          required={!credential}
        />
        <span className="field-hint">
          {credential
            ? `The stored key ends in ${credential.secretHint || "…"}. Enter a new one to replace it.`
            : "Stored encrypted. It cannot be shown again after saving."}
        </span>
      </label>
      <label className="choice">
        <input type="checkbox" checked={isDefault} onChange={(e) => setIsDefault(e.target.checked)} />
        <span>Use as the organization's default</span>
      </label>
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !valid}>
          {busy ? "Saving…" : credential ? "Save credential" : "Add credential"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

export function ModelCredentials() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const load = useLoad(`model-credentials:${org.slug}`, () => api.listModelCredentials(org.slug));
  // "new", a credential ID, or undefined when no form is open; keyed by org.
  const [editing, setEditing] = useState<{ org: string; target: string }>();
  const [busyId, setBusyId] = useState<string>();
  const [actionError, setActionError] = useState<string>();

  const credentials = [...(load.data ?? [])].sort((a, b) => (a.name ?? "").localeCompare(b.name ?? ""));
  const defaultCredential = credentials.find((c) => c.isDefault);
  const target = editing?.org === org.slug ? editing.target : undefined;
  const edited = target && target !== "new" ? credentials.find((c) => c.id === target) : undefined;
  const formOpen = target === "new" || edited !== undefined;

  async function act(id: string, what: string, fn: () => Promise<unknown>) {
    setBusyId(id);
    setActionError(undefined);
    try {
      await fn();
      await load.reload();
    } catch (err) {
      setActionError(`Could not ${what}: ${errorMessage(err)}`);
    } finally {
      setBusyId(undefined);
    }
  }

  const addButton = canManage && !formOpen && (
    <button type="button" className="btn btn-primary" onClick={() => setEditing({ org: org.slug, target: "new" })}>
      Add credential
    </button>
  );

  return (
    <>
      <PageHeader
        title="Model credentials"
        description="Which model account the reviewer uses."
        actions={credentials.length > 0 ? addButton || undefined : undefined}
      />
      <p className="muted">
        By default each runner uses whatever model account its machine is logged in to. A model credential lets the
        organization supply the endpoint and key instead, so every runner reviews with the same model and nobody
        configures machines one by one. The key is sent to the organization's own runners for the duration of a review
        and is never shown again after saving.
      </p>

      {actionError && <ErrorBanner message={actionError} />}
      {load.error && <ErrorBanner message={load.error} onRetry={() => void load.reload()} />}

      {formOpen && (
        <CredentialForm
          key={target}
          org={org.slug}
          credential={edited}
          onSaved={async () => {
            await load.reload();
            setEditing(undefined);
          }}
          onCancel={() => setEditing(undefined)}
        />
      )}

      {load.loading ? (
        <Loading label="Loading model credentials" />
      ) : credentials.length === 0 ? (
        !load.error &&
        !formOpen && (
          <div className="empty">
            <h2>No model credentials</h2>
            <p className="muted">
              Reviews use each runner's own login: the model account the machine running the runner is signed in to.
              Add a credential to have every runner use one endpoint and key that the organization controls.
            </p>
            {addButton}
            {!canManage && <p className="muted">Only organization admins can add credentials.</p>}
          </div>
        )
      ) : (
        <>
          <p>
            {defaultCredential ? (
              <>
                Reviews use <strong>{defaultCredential.name}</strong> unless a rule names another credential.
              </>
            ) : (
              "No default credential: reviews use each runner's own login unless a rule names a credential."
            )}
          </p>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Endpoint</th>
                  <th scope="col">Model</th>
                  <th scope="col">Key</th>
                  <th scope="col">Rules</th>
                  <th scope="col">Last used</th>
                  {canManage && (
                    <th scope="col">
                      <span className="visually-hidden">Actions</span>
                    </th>
                  )}
                </tr>
              </thead>
              <tbody>
                {credentials.map((c) => {
                  const id = c.id ?? "";
                  const busy = busyId !== undefined;
                  return (
                    <tr key={id}>
                      <th scope="row">
                        {c.name} {c.isDefault && <span className="chip">Default</span>}
                      </th>
                      <td>
                        {c.baseUrl ? <span className="mono-small">{c.baseUrl}</span> : DEFAULT_ENDPOINT}
                        <div className="muted">{schemeLabel(c.authScheme)}</div>
                      </td>
                      <td>{c.model || <span className="muted">harness default</span>}</td>
                      <td className="mono-small">••••{c.secretHint}</td>
                      <td className="muted">{usedBy(c.ruleCount)}</td>
                      <td title={formatDateTime(c.lastUsedAt, "")}>{timeAgo(c.lastUsedAt)}</td>
                      {canManage && (
                        <td className="row-actions">
                          <button
                            type="button"
                            className="btn btn-small"
                            disabled={busy}
                            onClick={() => setEditing({ org: org.slug, target: id })}
                          >
                            Edit
                          </button>
                          {!c.isDefault && (
                            <button
                              type="button"
                              className="btn btn-small"
                              disabled={busy}
                              onClick={() =>
                                void act(id, `make ${c.name} the default`, () =>
                                  api.updateModelCredential(org.slug, id, { ...bodyOf(c), isDefault: true }),
                                )
                              }
                            >
                              Make default
                            </button>
                          )}
                          <ConfirmButton
                            label="Delete"
                            confirmLabel={
                              defaultCredential && !c.isDefault
                                ? "Delete; rules using it fall back to the default credential"
                                : "Delete; rules using it fall back to each runner's own login"
                            }
                            disabled={busy}
                            onConfirm={() => act(id, `delete ${c.name}`, () => api.deleteModelCredential(org.slug, id))}
                          />
                        </td>
                      )}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </>
      )}
    </>
  );
}
