import { useState, type FormEvent } from "react";
import { api, type Org } from "../api";
import { errorMessage } from "../api/client";
import { ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useSession } from "../lib/session";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const UNITS = [
  { value: "minutes", label: "minutes", seconds: 60 },
  { value: "hours", label: "hours", seconds: 3600 },
  { value: "days", label: "days", seconds: 86400 },
] as const;
type Unit = (typeof UNITS)[number]["value"];

const MIN_TIMEOUT = 5 * 60;
const MAX_TIMEOUT = 7 * 86400;

/** Shows a duration in the largest unit that divides it evenly. */
function splitTimeout(seconds: number): { amount: string; unit: Unit } {
  for (const u of [...UNITS].reverse()) {
    if (seconds >= u.seconds && seconds % u.seconds === 0) return { amount: String(seconds / u.seconds), unit: u.value };
  }
  return { amount: String(Math.max(1, Math.round(seconds / 60))), unit: "minutes" };
}

function unitSeconds(unit: Unit): number {
  return UNITS.find((u) => u.value === unit)?.seconds ?? 60;
}

const MAX_TRUSTED_FORK_LOGINS = 100;
const GITHUB_LOGIN = /^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}$/;

/** Reads logins typed one per line or separated by commas or spaces, without a leading @, each once. */
function parseLogins(text: string): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const raw of text.split(/[\s,]+/)) {
    const login = raw.replace(/^@/, "");
    if (!login || seen.has(login.toLowerCase())) continue;
    seen.add(login.toLowerCase());
    out.push(login);
  }
  return out;
}

function SettingsForm({ org, canEdit, onSaved }: { org: Org; canEdit: boolean; onSaved: () => Promise<void> }) {
  const slug = org.slug ?? "";
  const limit = org.maxConcurrentRunsLimit || 1;
  const savedTimeout = splitTimeout(org.queueTimeoutSeconds ?? 86400);

  const [name, setName] = useState(org.name ?? "");
  const [concurrency, setConcurrency] = useState(String(org.maxConcurrentRuns ?? 1));
  const [amount, setAmount] = useState(savedTimeout.amount);
  const [unit, setUnit] = useState<Unit>(savedTimeout.unit);
  const [forkLogins, setForkLogins] = useState((org.trustedForkLogins ?? []).join("\n"));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [saved, setSaved] = useState(false);

  const maxRuns = Number(concurrency);
  const timeoutSeconds = Number(amount) * unitSeconds(unit);
  const concurrencyValid = Number.isInteger(maxRuns) && maxRuns >= 1 && maxRuns <= limit;
  const timeoutValid = Number.isInteger(timeoutSeconds) && timeoutSeconds >= MIN_TIMEOUT && timeoutSeconds <= MAX_TIMEOUT;
  const trusted = parseLogins(forkLogins);
  const badLogin = trusted.find((l) => !GITHUB_LOGIN.test(l));
  const trustedValid = !badLogin && trusted.length <= MAX_TRUSTED_FORK_LOGINS;
  const changed =
    name.trim() !== (org.name ?? "") ||
    maxRuns !== (org.maxConcurrentRuns ?? 1) ||
    timeoutSeconds !== (org.queueTimeoutSeconds ?? 86400) ||
    trusted.join("\n") !== (org.trustedForkLogins ?? []).join("\n");
  const valid = name.trim() !== "" && concurrencyValid && timeoutValid && trustedValid;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!canEdit || !valid || !changed) return;
    setBusy(true);
    setError(undefined);
    setSaved(false);
    try {
      await api.updateOrg(slug, {
        name: name.trim(),
        maxConcurrentRuns: maxRuns,
        queueTimeoutSeconds: timeoutSeconds,
        trustedForkLogins: trusted,
      });
      // The org switcher and every page read the org from the session.
      await onSaved();
      setSaved(true);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  function edit<T>(set: (v: T) => void) {
    return (v: T) => {
      setSaved(false);
      set(v);
    };
  }

  return (
    <form className="form form-wide" onSubmit={submit} aria-label="Organization settings">
      {!canEdit && <p className="muted">Only owners can change these settings.</p>}
      {error && <ErrorBanner message={error} />}

      <fieldset className="form-section" disabled={!canEdit || busy}>
        <legend>General</legend>
        <label className="field">
          <span className="field-label">Name</span>
          <input value={name} onChange={(e) => edit(setName)(e.target.value)} maxLength={100} required />
        </label>
        <label className="field">
          <span className="field-label">Slug</span>
          <input value={slug} readOnly aria-describedby="slug-hint" />
          <span className="field-hint" id="slug-hint">
            Used in URLs and by the CLI. It cannot be changed.
          </span>
        </label>
        {org.personal && (
          <p className="muted">This is your personal organization, created when you first signed in.</p>
        )}
      </fieldset>

      <fieldset className="form-section" disabled={!canEdit || busy}>
        <legend>Reviews</legend>
        <label className="field field-narrow">
          <span className="field-label">Maximum concurrent reviews</span>
          <input
            type="number"
            min={1}
            max={limit}
            step={1}
            inputMode="numeric"
            value={concurrency}
            onChange={(e) => edit(setConcurrency)(e.target.value)}
            aria-invalid={!concurrencyValid}
            required
          />
          <span className="field-hint">
            1 to {limit}, across all runners. Each runner's own limit still applies.
          </span>
        </label>
        <div className="field">
          <span className="field-label" id="queue-timeout-label">
            Queue timeout
          </span>
          <div className="form-row">
            <input
              className="field-narrow"
              type="number"
              min={1}
              step={1}
              inputMode="numeric"
              value={amount}
              onChange={(e) => edit(setAmount)(e.target.value)}
              aria-labelledby="queue-timeout-label"
              aria-invalid={!timeoutValid}
              required
            />
            <select value={unit} onChange={(e) => edit(setUnit)(e.target.value as Unit)} aria-label="Queue timeout unit">
              {UNITS.map((u) => (
                <option key={u.value} value={u.value}>
                  {u.label}
                </option>
              ))}
            </select>
          </div>
          <span className="field-hint">
            Reviews that wait longer for a runner are dropped. 5 minutes to 7 days.
          </span>
        </div>
      </fieldset>

      <fieldset className="form-section" disabled={!canEdit || busy}>
        <legend>Forks</legend>
        <label className="field">
          <span className="field-label">Trusted fork authors</span>
          <textarea
            value={forkLogins}
            onChange={(e) => edit(setForkLogins)(e.target.value)}
            rows={4}
            placeholder={"octocat\nhubot"}
            spellCheck={false}
            autoCapitalize="none"
            aria-invalid={!trustedValid}
          />
          <span className="field-hint">
            GitHub logins, one per line. A pull request from their own fork, opened and pushed by them, is reviewed
            automatically in every repository with auto review on, like one from the repository itself. Anyone else's
            fork is reviewed only when someone comments <code>/review</code>, because a review runs the fork's code on
            your runners. Accounts are looked up on GitHub when you save.
          </span>
          {badLogin && <span className="status-detail status-detail-failed">{badLogin} is not a GitHub login.</span>}
          {trusted.length > MAX_TRUSTED_FORK_LOGINS && (
            <span className="status-detail status-detail-failed">At most {MAX_TRUSTED_FORK_LOGINS} logins.</span>
          )}
        </label>
      </fieldset>

      {canEdit && (
        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={busy || !valid || !changed}>
            {busy ? "Saving…" : "Save settings"}
          </button>
          {saved && !changed && (
            <span className="muted" role="status">
              Saved.
            </span>
          )}
        </div>
      )}
    </form>
  );
}

function DangerZone({ org }: { org: Org }) {
  const slug = org.slug ?? "";
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (typed !== slug) return;
    setBusy(true);
    setError(undefined);
    try {
      await api.deleteOrg(slug);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
      return;
    }
    // A full load drops everything cached about the deleted organization.
    window.location.assign("/");
  }

  return (
    <form className="panel form form-wide danger-zone" onSubmit={submit} aria-label="Delete organization">
      <p>
        Deleting <strong>{org.name || slug}</strong> removes everything in it, including all runs. This cannot be
        undone. GitHub Apps stay installed on GitHub.
      </p>
      {error && <ErrorBanner message={error} />}
      <label className="field">
        <span className="field-label">
          Type <code>{slug}</code> to confirm
        </span>
        <input
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
        />
      </label>
      <div className="form-actions">
        <button type="submit" className="btn btn-danger" disabled={busy || typed !== slug}>
          {busy ? "Deleting…" : "Delete organization"}
        </button>
      </div>
    </form>
  );
}

export function Settings() {
  const sessionOrg = useOrg();
  const { reloadOrgs } = useSession();
  const load = useLoad(`org-settings:${sessionOrg.slug}`, () => api.getOrg(sessionOrg.slug));
  const org = load.data;
  const isOwner = sessionOrg.role === "ROLE_OWNER";

  return (
    <>
      <PageHeader title="Settings" description={`How ${sessionOrg.name || sessionOrg.slug} is set up.`} />
      {load.error && <ErrorBanner message={load.error} onRetry={() => void load.reload()} />}
      {load.loading ? (
        <Loading label="Loading settings" />
      ) : (
        org && (
          <>
            <SettingsForm
              key={org.slug}
              org={org}
              canEdit={isOwner}
              onSaved={async () => {
                await Promise.all([load.reload(), reloadOrgs()]);
              }}
            />
            <h2 className="section-title">Danger zone</h2>
            {org.personal ? (
              <p className="muted">A personal organization cannot be deleted.</p>
            ) : isOwner ? (
              <DangerZone key={org.slug} org={org} />
            ) : (
              <p className="muted">Only owners can delete the organization.</p>
            )}
          </>
        )
      )}
    </>
  );
}
