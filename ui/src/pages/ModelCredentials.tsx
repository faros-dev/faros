import { useState, type FormEvent } from "react";
import { api, type ModelCredential, type ModelCredentialAuthScheme, type ModelCredentialBody } from "../api";
import { errorMessage } from "../api/client";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useTableFilter } from "../components/filter";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const DEFAULT_ENDPOINT = "Anthropic API (default endpoint)";

function schemeLabel(scheme: ModelCredentialAuthScheme | undefined): string {
  if (scheme === "AUTH_SCHEME_OAUTH_TOKEN") return "Claude subscription token";
  return scheme === "AUTH_SCHEME_BEARER" ? "Bearer token" : "API key";
}

/** The scheme as the form can choose it: anything unknown is an API key. */
function schemeOf(scheme: ModelCredentialAuthScheme | undefined): ModelCredentialAuthScheme {
  return scheme === "AUTH_SCHEME_BEARER" || scheme === "AUTH_SCHEME_OAUTH_TOKEN" ? scheme : "AUTH_SCHEME_API_KEY";
}

function usedBy(rules: number | undefined, runners: number | undefined): string {
  const parts: string[] = [];
  if (rules) parts.push(`${rules} ${rules === 1 ? "rule" : "rules"}`);
  if (runners) parts.push(`${runners} ${runners === 1 ? "runner" : "runners"}`);
  return parts.length ? `used by ${parts.join(" and ")}` : "not used by any rule or runner";
}

/** The fields UpdateModelCredential replaces, with the secret left empty so the stored one is kept. */
function bodyOf(c: ModelCredential): ModelCredentialBody {
  return {
    name: c.name ?? "",
    baseUrl: c.baseUrl ?? "",
    authScheme: schemeOf(c.authScheme),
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
  // A subscription token signs in to Anthropic itself; there is no endpoint to choose.
  const subscription = authScheme === "AUTH_SCHEME_OAUTH_TOKEN";
  const plainHttp = !subscription && /^http:\/\//i.test(baseUrl.trim());

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    const body: ModelCredentialBody = {
      name: name.trim(),
      baseUrl: subscription ? "" : baseUrl.trim(),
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
      {!subscription && (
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
          <span className="field-hint">Empty for the Anthropic API, or your gateway's URL.</span>
        </label>
      )}
      {plainHttp && (
        <div className="banner banner-warn" role="status">
          Plain http: the key would travel unencrypted.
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
            API key <span className="muted">(Anthropic API)</span>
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
            Bearer token <span className="muted">(most gateways)</span>
          </span>
        </label>
        <label className="choice">
          <input
            type="radio"
            name="auth-scheme"
            checked={subscription}
            onChange={() => setAuthScheme("AUTH_SCHEME_OAUTH_TOKEN")}
          />
          <span>
            Claude subscription token <span className="muted">(from claude setup-token)</span>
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
        <span className="field-hint">Empty for the harness's default.</span>
      </label>
      <label className="field">
        <span className="field-label">{authScheme === "AUTH_SCHEME_API_KEY" ? "Key" : "Token"}</span>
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
            ? `Stored key ends in ${credential.secretHint || "…"}. Enter a new one to replace it.`
            : "Stored encrypted and never shown again."}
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
  const filter = useTableFilter(credentials, {
    noun: "credentials",
    text: (c) => [c.name, c.baseUrl, c.model],
    facets: [
      {
        key: "used",
        label: "Use",
        options: [
          { value: "yes", label: "Used by a rule", test: (c) => (c.ruleCount ?? 0) > 0 },
          { value: "runner", label: "Used by a runner", test: (c) => (c.runnerCount ?? 0) > 0 },
          { value: "no", label: "Unused", test: (c) => (c.ruleCount ?? 0) + (c.runnerCount ?? 0) === 0 },
        ],
      },
    ],
  });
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
        Without one, each runner uses its machine's own login. A credential makes every runner use the same endpoint
        and key. Runners get the key only for the length of a review.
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
              Reviews use each runner's own login. Add a credential to give every runner the same endpoint and key.
            </p>
            {addButton}
            {!canManage && <p className="muted">Admins only.</p>}
          </div>
        )
      ) : (
        <>
          <p>
            {defaultCredential ? (
              <>
                Reviews use <strong>{defaultCredential.name}</strong> unless the rule or the runner names another credential. A rule's wins.
              </>
            ) : (
              "No default: reviews use each runner's own login unless the rule or the runner names a credential. A rule's wins."
            )}
          </p>
          {filter.bar}
          {filter.rows.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Name</th>
                    <th scope="col">Endpoint</th>
                    <th scope="col">Model</th>
                    <th scope="col">Key</th>
                    <th scope="col">Used by</th>
                    <th scope="col">Last used</th>
                    {canManage && (
                      <th scope="col">
                        <span className="visually-hidden">Actions</span>
                      </th>
                    )}
                  </tr>
                </thead>
                <tbody>
                  {filter.rows.map((c) => {
                    const id = c.id ?? "";
                    const busy = busyId !== undefined;
                    return (
                      <tr key={id}>
                        <th scope="row">
                          {c.name} {c.isDefault && <span className="chip">Default</span>}
                        </th>
                        <td>
                          {c.baseUrl ? <span className="mono-small">{c.baseUrl}</span> : c.authScheme === "AUTH_SCHEME_OAUTH_TOKEN" ? "Claude subscription" : DEFAULT_ENDPOINT}
                          <div className="muted">{schemeLabel(c.authScheme)}</div>
                        </td>
                        <td>{c.model || <span className="muted">harness default</span>}</td>
                        <td className="mono-small">••••{c.secretHint}</td>
                        <td className="muted">{usedBy(c.ruleCount, c.runnerCount)}</td>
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
                                  ? "Delete (its rules and runners use the default)"
                                  : "Delete (its rules and runners use the runner's login)"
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
          )}
        </>
      )}
    </>
  );
}
