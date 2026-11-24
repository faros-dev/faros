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

function SettingsForm({ org, canEdit, onSaved }: { org: Org; canEdit: boolean; onSaved: () => Promise<void> }) {
  const slug = org.slug ?? "";
  const limit = org.maxConcurrentRunsLimit || 1;
  const savedTimeout = splitTimeout(org.queueTimeoutSeconds ?? 86400);

  const [name, setName] = useState(org.name ?? "");
  const [concurrency, setConcurrency] = useState(String(org.maxConcurrentRuns ?? 1));
  const [amount, setAmount] = useState(savedTimeout.amount);
  const [unit, setUnit] = useState<Unit>(savedTimeout.unit);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [saved, setSaved] = useState(false);

  const maxRuns = Number(concurrency);
  const timeoutSeconds = Number(amount) * unitSeconds(unit);
  const concurrencyValid = Number.isInteger(maxRuns) && maxRuns >= 1 && maxRuns <= limit;
  const timeoutValid = Number.isInteger(timeoutSeconds) && timeoutSeconds >= MIN_TIMEOUT && timeoutSeconds <= MAX_TIMEOUT;
  const changed =
    name.trim() !== (org.name ?? "") ||
    maxRuns !== (org.maxConcurrentRuns ?? 1) ||
    timeoutSeconds !== (org.queueTimeoutSeconds ?? 86400);
  const valid = name.trim() !== "" && concurrencyValid && timeoutValid;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!canEdit || !valid || !changed) return;
    setBusy(true);
    setError(undefined);
    setSaved(false);
    try {
      await api.updateOrg(slug, { name: name.trim(), maxConcurrentRuns: maxRuns, queueTimeoutSeconds: timeoutSeconds });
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
            Between 1 and {limit}, across all of the organization's runners. Each runner's own limit still applies.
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
            A review that waits longer than this for a runner is given up. Between 5 minutes and 7 days.
          </span>
        </div>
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
        Deleting <strong>{org.name || slug}</strong> removes its runners, GitHub connections, repositories, rules,
        prompts, skills, model credentials and all runs. This cannot be undone. GitHub Apps stay installed on GitHub
        until you remove them there.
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
