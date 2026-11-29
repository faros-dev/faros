import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import {
  api,
  type ModelCredential,
  type Prompt,
  type ReviewPreview,
  type Rule,
  type RuleBody,
  type Skill,
} from "../api";
import { errorMessage } from "../api/client";
import { useTableFilter } from "../components/filter";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const BUILT_IN = "built-in instructions";

/** One pattern per line; blank lines are dropped. */
function toLines(text: string): string[] {
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "");
}

function toLabels(text: string): string[] {
  return text
    .split(",")
    .map((l) => l.trim())
    .filter((l) => l !== "");
}

/** The fields UpdateRule replaces, taken from a rule as the server returned it. */
function bodyOf(rule: Rule): RuleBody {
  return {
    name: rule.name ?? "",
    enabled: !!rule.enabled,
    match: {
      repositories: rule.match?.repositories ?? [],
      baseBranches: rule.match?.baseBranches ?? [],
      paths: rule.match?.paths ?? [],
    },
    action: {
      skip: !!rule.action?.skip,
      promptId: rule.action?.promptId ?? "",
      skillIds: rule.action?.skillIds ?? [],
      reviewDrafts: !!rule.action?.reviewDrafts,
      runnerLabels: rule.action?.runnerLabels ?? [],
      harness: rule.action?.harness ?? "",
      modelCredentialId: rule.action?.modelCredentialId ?? "",
    },
  };
}

function matchSummary(rule: Rule): string {
  const parts: string[] = [];
  const repos = rule.match?.repositories ?? [];
  const branches = rule.match?.baseBranches ?? [];
  const paths = rule.match?.paths ?? [];
  if (repos.length > 0) parts.push(`Repositories ${repos.join(", ")}`);
  if (branches.length > 0) parts.push(`Branches ${branches.join(", ")}`);
  if (paths.length > 0) parts.push(`Paths ${paths.join(", ")}`);
  return parts.length > 0 ? parts.join(" · ") : "All pull requests";
}

function ActionSummary({
  rule,
  prompts,
  skills,
  credentials,
}: {
  rule: Rule;
  prompts: Prompt[];
  skills: Skill[];
  credentials: ModelCredential[];
}) {
  const action = rule.action ?? {};
  if (action.skip) return <span className="badge badge-plain badge-failed">Skip</span>;
  const prompt = action.promptId ? prompts.find((p) => p.id === action.promptId) : undefined;
  // A prompt ID the list does not contain was deleted; the server falls back too.
  const promptName = prompt?.name ?? BUILT_IN;
  const skillIds = action.skillIds ?? [];
  const labels = action.runnerLabels ?? [];
  return (
    <span className="rule-action">
      <span>Review with {promptName}</span>
      {(skillIds.length > 0 || action.reviewDrafts || labels.length > 0 || action.modelCredentialId) && (
        <span className="chips">
          {action.modelCredentialId && (
            <span className="chip" title="Model credential">
              model: {credentials.find((c) => c.id === action.modelCredentialId)?.name ?? "deleted credential"}
            </span>
          )}
          {skillIds.map((id) => (
            <span key={`skill:${id}`} className="chip" title="Skill">
              {skills.find((s) => s.id === id)?.name ?? "deleted skill"}
            </span>
          ))}
          {action.reviewDrafts && <span className="chip chip-plain">drafts too</span>}
          {labels.map((l) => (
            <span key={`label:${l}`} className="chip" title="Runner label">
              runner: {l}
            </span>
          ))}
        </span>
      )}
    </span>
  );
}

function RuleForm({
  org,
  rule,
  prompts,
  skills,
  credentials,
  onSaved,
  onCancel,
}: {
  org: string;
  /** The rule being edited, or undefined when creating one. */
  rule: Rule | undefined;
  prompts: Prompt[];
  skills: Skill[];
  credentials: ModelCredential[];
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const initial = rule ? bodyOf(rule) : undefined;
  const [name, setName] = useState(initial?.name ?? "");
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const [repositories, setRepositories] = useState((initial?.match.repositories ?? []).join("\n"));
  const [baseBranches, setBaseBranches] = useState((initial?.match.baseBranches ?? []).join("\n"));
  const [paths, setPaths] = useState((initial?.match.paths ?? []).join("\n"));
  const [skip, setSkip] = useState(initial?.action.skip ?? false);
  const [promptId, setPromptId] = useState(initial?.action.promptId ?? "");
  const [skillIds, setSkillIds] = useState<string[]>(initial?.action.skillIds ?? []);
  const [reviewDrafts, setReviewDrafts] = useState(initial?.action.reviewDrafts ?? false);
  const [runnerLabels, setRunnerLabels] = useState((initial?.action.runnerLabels ?? []).join(", "));
  const [credentialId, setCredentialId] = useState(initial?.action.modelCredentialId ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const valid = name.trim() !== "";
  // Keep a deleted prompt selectable as itself so saving does not silently change it.
  const promptMissing = promptId !== "" && !prompts.some((p) => p.id === promptId);
  const credentialMissing = credentialId !== "" && !credentials.some((c) => c.id === credentialId);
  const defaultCredential = credentials.find((c) => c.isDefault);

  function toggleSkill(id: string, on: boolean) {
    setSkillIds((ids) => (on ? [...ids.filter((x) => x !== id), id] : ids.filter((x) => x !== id)));
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    const body: RuleBody = {
      name: name.trim(),
      enabled,
      match: { repositories: toLines(repositories), baseBranches: toLines(baseBranches), paths: toLines(paths) },
      action: skip
        ? {
            skip: true,
            promptId: "",
            skillIds: [],
            reviewDrafts: false,
            runnerLabels: [],
            harness: "",
            modelCredentialId: "",
          }
        : {
            skip: false,
            promptId: promptMissing ? "" : promptId,
            // Skills deleted since the rule was saved are dropped.
            skillIds: skillIds.filter((id) => skills.some((s) => s.id === id)),
            reviewDrafts,
            runnerLabels: toLabels(runnerLabels),
            harness: "",
            modelCredentialId: credentialMissing ? "" : credentialId,
          },
    };
    try {
      if (rule?.id) await api.updateRule(org, rule.id, body);
      else await api.createRule(org, body);
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form form-wide" onSubmit={submit} aria-label={rule ? `Edit rule ${rule.name}` : "New rule"}>
      <h2>{rule ? `Edit ${rule.name}` : "New rule"}</h2>
      {error && <ErrorBanner message={error} />}
      <div className="form-row">
        <label className="field">
          <span className="field-label">Name</span>
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Backend changes" required autoFocus />
        </label>
        <label className="choice rule-enabled">
          <input type="checkbox" role="switch" className="switch" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          <span>Enabled</span>
        </label>
      </div>

      <fieldset className="form-section">
        <legend>Match</legend>
        <p className="muted">
          Every list you fill in must match. <code>*</code> matches within a path segment, <code>**</code> across
          segments.
        </p>
        <label className="field">
          <span className="field-label">Repositories</span>
          <textarea
            className="code-area"
            rows={3}
            value={repositories}
            onChange={(e) => setRepositories(e.target.value)}
            placeholder={"acme/api\nacme/*"}
            spellCheck={false}
          />
          <span className="field-hint">One owner/name pattern per line. Empty: all.</span>
        </label>
        <label className="field">
          <span className="field-label">Base branches</span>
          <textarea
            className="code-area"
            rows={3}
            value={baseBranches}
            onChange={(e) => setBaseBranches(e.target.value)}
            placeholder={"main\nrelease/*"}
            spellCheck={false}
          />
          <span className="field-hint">Target branch, one pattern per line. Empty: any.</span>
        </label>
        <label className="field">
          <span className="field-label">Paths</span>
          <textarea
            className="code-area"
            rows={3}
            value={paths}
            onChange={(e) => setPaths(e.target.value)}
            placeholder={"src/**\n**/*.go"}
            spellCheck={false}
          />
          <span className="field-hint">
            At least one changed file must match. Empty: any.
          </span>
        </label>
      </fieldset>

      <fieldset className="form-section">
        <legend>Action</legend>
        <label className="choice">
          <input type="radio" name="rule-action" checked={!skip} onChange={() => setSkip(false)} />
          <span>Review</span>
        </label>
        <label className="choice">
          <input type="radio" name="rule-action" checked={skip} onChange={() => setSkip(true)} />
          <span>Skip these pull requests</span>
        </label>

        {!skip && (
          <>
            <label className="field">
              <span className="field-label">Prompt</span>
              <select value={promptMissing ? "" : promptId} onChange={(e) => setPromptId(e.target.value)}>
                <option value="">Built-in instructions</option>
                {prompts.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
              {promptMissing && (
                <span className="field-hint">Its prompt was deleted. It uses the built-in instructions.</span>
              )}
            </label>
            <fieldset className="field">
              <legend className="field-label">Skills</legend>
              {skills.length === 0 ? (
                <span className="field-hint">No skills yet.</span>
              ) : (
                skills.map((s) => (
                  <label key={s.id} className="choice">
                    <input
                      type="checkbox"
                      checked={!!s.id && skillIds.includes(s.id)}
                      onChange={(e) => s.id && toggleSkill(s.id, e.target.checked)}
                    />
                    <span>
                      {s.name}
                      {s.description && <span className="muted"> — {s.description}</span>}
                    </span>
                  </label>
                ))
              )}
            </fieldset>
            <label className="field">
              <span className="field-label">Model credential</span>
              <select value={credentialMissing ? "" : credentialId} onChange={(e) => setCredentialId(e.target.value)}>
                <option value="">
                  {defaultCredential
                    ? `The runner's, else the organization default (${defaultCredential.name})`
                    : "The runner's credential or its own login"}
                </option>
                {credentials.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
              </select>
              <span className="field-hint">
                {credentialMissing
                  ? "Its credential was deleted. It uses the default."
                  : "Without a default, each runner uses its own login."}
              </span>
            </label>
            <label className="choice">
              <input type="checkbox" checked={reviewDrafts} onChange={(e) => setReviewDrafts(e.target.checked)} />
              <span>Also review draft pull requests</span>
            </label>
            <label className="field">
              <span className="field-label">Runner labels</span>
              <input
                value={runnerLabels}
                onChange={(e) => setRunnerLabels(e.target.value)}
                placeholder="linux, gpu"
                autoCapitalize="none"
                spellCheck={false}
              />
              <span className="field-hint">
                Comma separated. Runners need all of them. Empty: any runner.
              </span>
            </label>
          </>
        )}
      </fieldset>

      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !valid}>
          {busy ? "Saving…" : rule ? "Save rule" : "Create rule"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function PreviewResult({ result }: { result: ReviewPreview }) {
  const skillNames = result.skillNames ?? [];
  const labels = result.runnerLabels ?? [];
  return (
    <div className="stack-small" aria-live="polite">
      <div className="run-status-line">
        <span className={`badge badge-plain ${result.wouldReview ? "badge-online" : "badge-offline"}`}>
          {result.wouldReview ? "Would be reviewed" : "Would not be reviewed"}
        </span>
        {result.skipReason && <span className="status-detail">{result.skipReason}</span>}
      </div>
      <dl className="facts">
        <div>
          <dt>Decided by</dt>
          <dd>{result.ruleName || "No rule matched: built-in behaviour"}</dd>
        </div>
        <div>
          <dt>Prompt</dt>
          <dd>{result.promptName || "Built-in instructions"}</dd>
        </div>
        <div>
          <dt>Model</dt>
          <dd>{result.modelCredentialName || "Runner's own login"}</dd>
        </div>
        <div>
          <dt>Skills</dt>
          <dd>
            {skillNames.length === 0 ? (
              "None"
            ) : (
              <span className="chips">
                {skillNames.map((n) => (
                  <span key={n} className="chip">
                    {n}
                  </span>
                ))}
              </span>
            )}
          </dd>
        </div>
        <div>
          <dt>Runner labels</dt>
          <dd>
            {labels.length === 0 ? (
              "Any runner"
            ) : (
              <span className="chips">
                {labels.map((l) => (
                  <span key={l} className="chip">
                    {l}
                  </span>
                ))}
              </span>
            )}
          </dd>
        </div>
        <div>
          <dt>Repository instructions</dt>
          <dd>
            {result.repositoryInstructions ? (
              <>
                <code>.reagent/review.md</code> is included
              </>
            ) : (
              <>
                No <code>.reagent/review.md</code>
              </>
            )}
          </dd>
        </div>
      </dl>
      {result.prompt && (
        <details className="disclosure">
          <summary>Full prompt the reviewer would receive</summary>
          <pre className="code-view">{result.prompt}</pre>
        </details>
      )}
    </div>
  );
}

function Preview({ org, orgPath }: { org: string; orgPath: string }) {
  const repos = useLoad(`preview-repositories:${org}`, () => api.listRepositories(org));
  const [repositoryId, setRepositoryId] = useState("");
  const [number, setNumber] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [result, setResult] = useState<ReviewPreview>();

  const enabled = (repos.data ?? [])
    .filter((r) => r.enabled && r.id)
    .sort((a, b) => (a.fullName ?? "").localeCompare(b.fullName ?? ""));
  const selected = repositoryId || enabled[0]?.id || "";
  const prNumber = Number(number);
  const valid = selected !== "" && Number.isInteger(prNumber) && prNumber > 0;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    setResult(undefined);
    try {
      setResult(await api.previewReview(org, selected, prNumber));
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="panel" aria-label="Preview">
      <p className="muted">
        Check which rule and prompt a pull request would get, without starting a review.
      </p>
      {repos.error && <ErrorBanner message={repos.error} onRetry={() => void repos.reload()} />}
      {repos.loading ? (
        <Loading label="Loading repositories" />
      ) : enabled.length === 0 ? (
        !repos.error && (
          <p className="muted">
            No repository has reviews turned on. Turn them on under <Link to={`${orgPath}/repositories`}>Repositories</Link>{" "}
            first.
          </p>
        )
      ) : (
        <form className="form-row" onSubmit={submit}>
          <label className="field">
            <span className="field-label">Repository</span>
            <select value={selected} onChange={(e) => setRepositoryId(e.target.value)}>
              {enabled.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.fullName}
                </option>
              ))}
            </select>
          </label>
          <label className="field field-narrow">
            <span className="field-label">Pull request number</span>
            <input
              type="number"
              min={1}
              step={1}
              inputMode="numeric"
              value={number}
              onChange={(e) => setNumber(e.target.value)}
              placeholder="42"
              required
            />
          </label>
          <button type="submit" className="btn" disabled={busy || !valid}>
            {busy ? "Checking…" : "Preview"}
          </button>
        </form>
      )}
      {error && <ErrorBanner message={error} />}
      {result && <PreviewResult result={result} />}
    </section>
  );
}

export function Rules() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const orgPath = `/orgs/${encodeURIComponent(org.slug)}`;

  const rulesLoad = useLoad(`rules:${org.slug}`, () => api.listRules(org.slug));
  const promptsLoad = useLoad(`rule-prompts:${org.slug}`, () => api.listPrompts(org.slug));
  const skillsLoad = useLoad(`rule-skills:${org.slug}`, () => api.listSkills(org.slug));
  const credentialsLoad = useLoad(`rule-credentials:${org.slug}`, () => api.listModelCredentials(org.slug));

  // "new", a rule ID, or undefined when no form is open; keyed by org.
  const [editing, setEditing] = useState<{ org: string; target: string }>();
  const [busyId, setBusyId] = useState<string>();
  const [actionError, setActionError] = useState<string>();

  const rules = [...(rulesLoad.data ?? [])].sort((a, b) => (a.position ?? 0) - (b.position ?? 0));
  const prompts = promptsLoad.data?.prompts ?? [];
  const skills = skillsLoad.data ?? [];
  const credentials = credentialsLoad.data ?? [];
  const target = editing?.org === org.slug ? editing.target : undefined;
  const editedRule = target && target !== "new" ? rules.find((r) => r.id === target) : undefined;
  const formOpen = target === "new" || editedRule !== undefined;
  const filter = useTableFilter(rules, {
    noun: "rules",
    text: (r) => [
      r.name,
      matchSummary(r),
      r.action?.skip ? "skip" : (prompts.find((p) => p.id === r.action?.promptId)?.name ?? BUILT_IN),
      credentials.find((c) => c.id === r.action?.modelCredentialId)?.name,
      ...(r.action?.skillIds ?? []).map((id) => skills.find((s) => s.id === id)?.name),
      ...(r.action?.runnerLabels ?? []),
    ],
    facets: [
      {
        key: "state",
        label: "State",
        options: [
          { value: "enabled", label: "Enabled", test: (r) => !!r.enabled },
          { value: "disabled", label: "Disabled", test: (r) => !r.enabled },
        ],
      },
      {
        key: "action",
        label: "Action",
        options: [
          { value: "review", label: "Review", test: (r) => !r.action?.skip },
          { value: "skip", label: "Skip", test: (r) => !!r.action?.skip },
        ],
      },
    ],
  });
  // The form needs the prompt, skill and credential lists to offer choices.
  const choicesReady = !promptsLoad.loading && !skillsLoad.loading && !credentialsLoad.loading;

  async function act(id: string, what: string, fn: () => Promise<unknown>) {
    setBusyId(id);
    setActionError(undefined);
    try {
      await fn();
      await rulesLoad.reload();
    } catch (err) {
      setActionError(`Could not ${what}: ${errorMessage(err)}`);
    } finally {
      setBusyId(undefined);
    }
  }

  function setEnabled(rule: Rule, enabled: boolean) {
    const id = rule.id;
    if (!id) return;
    void act(id, `${enabled ? "enable" : "disable"} ${rule.name}`, () =>
      api.updateRule(org.slug, id, { ...bodyOf(rule), enabled }),
    );
  }

  function move(index: number, delta: -1 | 1) {
    const ids = rules.map((r) => r.id ?? "");
    const other = index + delta;
    if (other < 0 || other >= ids.length) return;
    [ids[index], ids[other]] = [ids[other], ids[index]];
    void act(ids[other], "reorder the rules", () => api.reorderRules(org.slug, ids));
  }

  const newButton = canManage && !formOpen && (
    <button type="button" className="btn btn-primary" onClick={() => setEditing({ org: org.slug, target: "new" })}>
      New rule
    </button>
  );

  return (
    <>
      <PageHeader title="Rules" description="Which pull requests are reviewed, and how." actions={newButton || undefined} />
      <p className="muted">
        The first enabled rule that matches decides, top to bottom. Without a match, the built-in instructions apply.
      </p>

      {actionError && <ErrorBanner message={actionError} />}
      {rulesLoad.error && <ErrorBanner message={rulesLoad.error} onRetry={() => void rulesLoad.reload()} />}
      {promptsLoad.error && (
        <ErrorBanner message={`Could not load prompts: ${promptsLoad.error}`} onRetry={() => void promptsLoad.reload()} />
      )}
      {skillsLoad.error && (
        <ErrorBanner message={`Could not load skills: ${skillsLoad.error}`} onRetry={() => void skillsLoad.reload()} />
      )}

      {credentialsLoad.error && (
        <ErrorBanner
          message={`Could not load model credentials: ${credentialsLoad.error}`}
          onRetry={() => void credentialsLoad.reload()}
        />
      )}

      {formOpen &&
        (choicesReady ? (
          <RuleForm
            key={target}
            org={org.slug}
            rule={editedRule}
            prompts={prompts}
            skills={skills}
            credentials={credentials}
            onSaved={async () => {
              await rulesLoad.reload();
              setEditing(undefined);
            }}
            onCancel={() => setEditing(undefined)}
          />
        ) : (
          <Loading label="Loading prompts, skills and model credentials" />
        ))}

      {rulesLoad.loading ? (
        <Loading label="Loading rules" />
      ) : (
        !(rulesLoad.error && rules.length === 0) && (
          <>
            {filter.bar}
            {filter.active && filter.rows.length === 0 && filter.none}
            <ol className="rule-list">
              {filter.rows.map((rule) => {
                const id = rule.id ?? "";
                // The place among all rules: that is what decides, filtered or not.
                const i = rules.indexOf(rule);
                const busy = busyId !== undefined;
                return (
                  <li key={id} className={`rule-row${rule.enabled ? "" : " rule-row-off"}`}>
                    <span className="rule-position" aria-hidden="true">
                      {i + 1}
                    </span>
                    <div className="rule-main">
                      <div className="card-title">
                        <strong>{rule.name}</strong>
                        {!rule.enabled && <span className="chip chip-plain">disabled</span>}
                      </div>
                      <div className="rule-line">
                        <span className="rule-key">When</span>
                        <span className="rule-value">{matchSummary(rule)}</span>
                      </div>
                      <div className="rule-line">
                        <span className="rule-key">Then</span>
                        <ActionSummary rule={rule} prompts={prompts} skills={skills} credentials={credentials} />
                      </div>
                    </div>
                    <div className="card-actions">
                      <input
                        type="checkbox"
                        role="switch"
                        className="switch"
                        checked={!!rule.enabled}
                        disabled={!canManage || busy}
                        aria-label={`Rule ${rule.name} enabled`}
                        title={canManage ? undefined : "Admins only"}
                        onChange={(e) => setEnabled(rule, e.target.checked)}
                      />
                      {canManage && (
                        <>
                          <button
                            type="button"
                            className="btn btn-small"
                            disabled={busy || filter.active || i === 0}
                            title={filter.active ? "Clear the filter to reorder" : undefined}
                            aria-label={`Move ${rule.name} up`}
                            onClick={() => move(i, -1)}
                          >
                            ↑
                          </button>
                          <button
                            type="button"
                            className="btn btn-small"
                            disabled={busy || filter.active || i === rules.length - 1}
                            title={filter.active ? "Clear the filter to reorder" : undefined}
                            aria-label={`Move ${rule.name} down`}
                            onClick={() => move(i, 1)}
                          >
                            ↓
                          </button>
                          <button
                            type="button"
                            className="btn btn-small"
                            disabled={busy}
                            onClick={() => setEditing({ org: org.slug, target: id })}
                          >
                            Edit
                          </button>
                          <ConfirmButton
                            label="Delete"
                            confirmLabel="Delete rule"
                            disabled={busy}
                            onConfirm={() => act(id, `delete ${rule.name}`, () => api.deleteRule(org.slug, id))}
                          />
                        </>
                      )}
                    </div>
                  </li>
                );
              })}
              <li className="rule-row rule-row-fallback">
                <span className="rule-position" aria-hidden="true">
                  …
                </span>
                <div className="rule-main">
                  <div className="rule-line">
                    <span className="rule-key">Otherwise</span>
                    <span className="rule-value">
                      Review with the built-in instructions
                      {rules.length === 0 ? ", for every pull request" : ""}
                    </span>
                  </div>
                </div>
              </li>
            </ol>
          </>
        )
      )}

      <h2 className="section-title">Preview</h2>
      <Preview key={org.slug} org={org.slug} orgPath={orgPath} />
    </>
  );
}
