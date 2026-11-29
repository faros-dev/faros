import { useState, type FormEvent } from "react";
import { api, type Prompt } from "../api";
import { errorMessage } from "../api/client";
import { useTableFilter } from "../components/filter";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

function usedBy(count: number | undefined): string {
  const n = count ?? 0;
  if (n === 0) return "not used by any rule";
  return `used by ${n} ${n === 1 ? "rule" : "rules"}`;
}

function PromptForm({
  org,
  prompt,
  defaultInstructions,
  onSaved,
  onCancel,
}: {
  org: string;
  /** The prompt being edited, or undefined when creating one. */
  prompt: Prompt | undefined;
  defaultInstructions: string;
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const [name, setName] = useState(prompt?.name ?? "");
  const [instructions, setInstructions] = useState(prompt?.instructions ?? "");
  const [confirmReplace, setConfirmReplace] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const valid = name.trim() !== "" && instructions.trim() !== "";

  function fillDefault() {
    setInstructions(defaultInstructions);
    setConfirmReplace(false);
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    try {
      if (prompt?.id) await api.updatePrompt(org, prompt.id, name.trim(), instructions);
      else await api.createPrompt(org, name.trim(), instructions);
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form form-wide" onSubmit={submit} aria-label={prompt ? `Edit prompt ${prompt.name}` : "New prompt"}>
      <h2>{prompt ? `Edit ${prompt.name}` : "New prompt"}</h2>
      {prompt && (
        <p className="muted">
          Saving creates version {(prompt.version ?? 1) + 1}. Queued runs keep the old text.
        </p>
      )}
      {error && <ErrorBanner message={error} />}
      <label className="field">
        <span className="field-label">Name</span>
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="backend" required autoFocus={!prompt} />
      </label>
      <label className="field">
        <span className="field-label">Instructions</span>
        <textarea
          className="code-area"
          rows={18}
          value={instructions}
          onChange={(e) => setInstructions(e.target.value)}
          spellCheck={false}
          required
        />
        <span className="field-hint">
          What to look for and what to leave alone. The answer format is fixed.
        </span>
      </label>
      {defaultInstructions && (
        <div className="form-actions">
          {confirmReplace ? (
            <span className="confirm">
              <span className="muted">Replace what you have written?</span>
              <button type="button" className="btn btn-small" onClick={fillDefault}>
                Replace
              </button>
              <button type="button" className="btn btn-small" onClick={() => setConfirmReplace(false)}>
                Keep mine
              </button>
            </span>
          ) : (
            <button
              type="button"
              className="btn btn-small"
              onClick={() => (instructions.trim() === "" ? fillDefault() : setConfirmReplace(true))}
            >
              Start from the built-in instructions
            </button>
          )}
        </div>
      )}
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !valid}>
          {busy ? "Saving…" : prompt ? "Save new version" : "Create prompt"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

export function Prompts() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const load = useLoad(`prompts:${org.slug}`, () => api.listPrompts(org.slug));
  // "new", a prompt ID, or undefined when no form is open. Keyed by org so an
  // open form does not follow the user to another organization.
  const [editing, setEditing] = useState<{ org: string; target: string }>();
  const [actionError, setActionError] = useState<string>();

  const prompts = [...(load.data?.prompts ?? [])].sort((a, b) => (a.name ?? "").localeCompare(b.name ?? ""));
  const filter = useTableFilter(prompts, {
    noun: "prompts",
    text: (p) => [p.name],
    facets: [
      {
        key: "used",
        label: "Rules",
        options: [
          { value: "yes", label: "Used by a rule", test: (p) => (p.ruleCount ?? 0) > 0 },
          { value: "no", label: "Unused", test: (p) => (p.ruleCount ?? 0) === 0 },
        ],
      },
    ],
  });
  const defaultInstructions = load.data?.defaultInstructions ?? "";
  const target = editing?.org === org.slug ? editing.target : undefined;
  const editedPrompt = target && target !== "new" ? prompts.find((p) => p.id === target) : undefined;
  const formOpen = target === "new" || editedPrompt !== undefined;

  async function remove(p: Prompt) {
    if (!p.id) return;
    setActionError(undefined);
    try {
      await api.deletePrompt(org.slug, p.id);
      await load.reload();
    } catch (err) {
      setActionError(`Could not delete ${p.name}: ${errorMessage(err)}`);
    }
  }

  const newButton = canManage && !formOpen && (
    <button type="button" className="btn btn-primary" onClick={() => setEditing({ org: org.slug, target: "new" })}>
      New prompt
    </button>
  );

  return (
    <>
      <PageHeader
        title="Prompts"
        description="What the reviewer should look for."
        actions={prompts.length > 0 ? newButton : undefined}
      />
      <p className="muted">
        Attach a prompt to pull requests with a rule. A repository can add its own instructions in{" "}
        <code>.reagent/review.md</code> on its default branch.
      </p>

      {actionError && <ErrorBanner message={actionError} />}
      {load.error && <ErrorBanner message={load.error} onRetry={() => void load.reload()} />}

      {formOpen && (
        <PromptForm
          key={target}
          org={org.slug}
          prompt={editedPrompt}
          defaultInstructions={defaultInstructions}
          onSaved={async () => {
            await load.reload();
            setEditing(undefined);
          }}
          onCancel={() => setEditing(undefined)}
        />
      )}

      {load.loading ? (
        <Loading label="Loading prompts" />
      ) : prompts.length === 0 ? (
        !load.error &&
        !formOpen && (
          <div className="empty">
            <h2>No prompts yet</h2>
            <p className="muted">
              Reviews use the built-in instructions below. To change them, create a prompt and point a rule at it.
            </p>
            {newButton}
          </div>
        )
      ) : (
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
                    <th scope="col">Version</th>
                    <th scope="col">Updated</th>
                    <th scope="col">Rules</th>
                    {canManage && (
                      <th scope="col">
                        <span className="visually-hidden">Actions</span>
                      </th>
                    )}
                  </tr>
                </thead>
                <tbody>
                  {filter.rows.map((p) => (
                    <tr key={p.id}>
                      <th scope="row">{p.name}</th>
                      <td>v{p.version ?? 1}</td>
                      <td title={formatDateTime(p.updatedAt, "")}>{timeAgo(p.updatedAt, "—")}</td>
                      <td className="muted">{usedBy(p.ruleCount)}</td>
                      {canManage && (
                        <td className="row-actions">
                          <button
                            type="button"
                            className="btn btn-small"
                            onClick={() => p.id && setEditing({ org: org.slug, target: p.id })}
                          >
                            Edit
                          </button>
                          <ConfirmButton
                            label="Delete"
                            confirmLabel={
                              (p.ruleCount ?? 0) > 0
                                ? "Delete (its rules use the built-in instructions)"
                                : "Delete prompt"
                            }
                            onConfirm={() => remove(p)}
                          />
                        </td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}

      {defaultInstructions && (
        <details className="disclosure">
          <summary>Built-in instructions</summary>
          <p className="muted">Used when no rule matches a pull request, or the matching rule names no prompt.</p>
          <pre className="code-view">{defaultInstructions}</pre>
        </details>
      )}
    </>
  );
}
