import { useRef, useState, type FormEvent } from "react";
import { api, type Skill } from "../api";
import { errorMessage } from "../api/client";
import { useTableFilter } from "../components/filter";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

// Limits the server enforces; shown here as a warning before saving.
const MAX_FILES = 20;
const MAX_BYTES = 256 * 1024;

const SKILL_TEMPLATE = `# Skill name

When to use: say which pull requests this applies to, for example "changes under services/billing".

## What to check

- State each rule the way you would tell a new teammate, with the reason behind it.
- Name the functions, packages or patterns the reviewer should look for.
- Say what the correct alternative is, so a finding can suggest it.

## What not to flag

- List the known exceptions, so the reviewer does not report them.
`;

const encoder = new TextEncoder();

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function usedBy(count: number | undefined): string {
  const n = count ?? 0;
  if (n === 0) return "not used by any rule";
  return `used by ${n} ${n === 1 ? "rule" : "rules"}`;
}

interface DraftFile {
  /** Stable identity for React while paths are being edited. */
  key: number;
  path: string;
  content: string;
}

function SkillForm({
  org,
  skill,
  onSaved,
  onCancel,
}: {
  org: string;
  /** The skill being edited, loaded with its files, or undefined when creating one. */
  skill: Skill | undefined;
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const nextKey = useRef(0);
  const [name, setName] = useState(skill?.name ?? "");
  const [description, setDescription] = useState(skill?.description ?? "");
  const [files, setFiles] = useState<DraftFile[]>(() =>
    skill
      ? (skill.files ?? []).map((f) => ({ key: nextKey.current++, path: f.path ?? "", content: f.content ?? "" }))
      : [{ key: nextKey.current++, path: "SKILL.md", content: SKILL_TEMPLATE }],
  );
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const totalBytes = files.reduce((sum, f) => sum + encoder.encode(f.content).length, 0);
  const paths = files.map((f) => f.path.trim());
  const duplicate = paths.find((p, i) => p !== "" && paths.indexOf(p) !== i);
  const valid = name.trim() !== "" && files.length > 0 && paths.every((p) => p !== "") && !duplicate;

  function update(key: number, patch: Partial<DraftFile>) {
    setFiles((list) => list.map((f) => (f.key === key ? { ...f, ...patch } : f)));
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    const body = { description: description.trim(), files: files.map((f) => ({ path: f.path.trim(), content: f.content })) };
    try {
      if (skill?.id) await api.updateSkill(org, skill.id, body);
      else await api.createSkill(org, { name: name.trim(), ...body });
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form form-wide" onSubmit={submit} aria-label={skill ? `Edit skill ${skill.name}` : "New skill"}>
      <h2>{skill ? `Edit ${skill.name}` : "New skill"}</h2>
      {error && <ErrorBanner message={error} />}
      {!skill && (
        <label className="field">
          <span className="field-label">Name</span>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="billing-rules"
            autoCapitalize="none"
            spellCheck={false}
            required
            autoFocus
          />
          <span className="field-hint">Cannot be changed later.</span>
        </label>
      )}
      <label className="field">
        <span className="field-label">Description</span>
        <input
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          placeholder="Conventions for money handling in the billing service"
        />
        <span className="field-hint">When the reviewer should read it, in one line.</span>
      </label>

      <fieldset className="skill-files">
        <legend className="field-label">Files</legend>
        {files.map((f, i) => (
          <div key={f.key} className="skill-file">
            <div className="form-row">
              <label className="field">
                <span className="field-label">Path</span>
                <input
                  value={f.path}
                  onChange={(e) => update(f.key, { path: e.target.value })}
                  placeholder="docs/errors.md"
                  autoCapitalize="none"
                  spellCheck={false}
                  required
                />
              </label>
              {files.length > 1 && (
                <ConfirmButton
                  label="Remove file"
                  confirmLabel={`Remove ${f.path.trim() || `file ${i + 1}`}`}
                  onConfirm={async () => setFiles((list) => list.filter((x) => x.key !== f.key))}
                />
              )}
            </div>
            <label className="field">
              <span className="field-label">Content of {f.path.trim() || `file ${i + 1}`}</span>
              <textarea
                className="code-area"
                rows={f.path.trim() === "SKILL.md" ? 16 : 10}
                value={f.content}
                onChange={(e) => update(f.key, { content: e.target.value })}
                spellCheck={false}
              />
            </label>
          </div>
        ))}
        <div className="form-actions">
          <button
            type="button"
            className="btn btn-small"
            onClick={() => setFiles((list) => [...list, { key: nextKey.current++, path: "", content: "" }])}
          >
            Add file
          </button>
          <span className="muted" role="status">
            {files.length} {files.length === 1 ? "file" : "files"}, {formatBytes(totalBytes)}
          </span>
        </div>
      </fieldset>

      {duplicate && <p className="banner banner-warn">Two files share the path {duplicate}. Each path must be unique.</p>}
      {!paths.includes("SKILL.md") && (
        <p className="banner banner-warn">
          No <code>SKILL.md</code>. The reviewer reads that file first.
        </p>
      )}
      {(files.length > MAX_FILES || totalBytes > MAX_BYTES) && (
        <p className="banner banner-warn">
          Too large: a skill holds at most {MAX_FILES} files and {formatBytes(MAX_BYTES)}.
        </p>
      )}

      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !valid}>
          {busy ? "Saving…" : skill ? "Save skill" : "Create skill"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** Loads a skill with its files before showing the edit form. */
function EditSkill({ org, id, onSaved, onCancel }: { org: string; id: string; onSaved: () => Promise<void>; onCancel: () => void }) {
  const skill = useLoad(`skill:${org}:${id}`, () => api.getSkill(org, id));
  if (skill.loading) return <Loading label="Loading skill" />;
  if (!skill.data) {
    return (
      <div className="panel">
        <ErrorBanner message={skill.error ?? "Could not load the skill."} onRetry={() => void skill.reload()} />
        <div className="form-actions">
          <button type="button" className="btn" onClick={onCancel}>
            Cancel
          </button>
        </div>
      </div>
    );
  }
  return <SkillForm org={org} skill={skill.data} onSaved={onSaved} onCancel={onCancel} />;
}

export function Skills() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const load = useLoad(`skills:${org.slug}`, () => api.listSkills(org.slug));
  // "new", a skill ID, or undefined when no form is open; keyed by org.
  const [editing, setEditing] = useState<{ org: string; target: string }>();
  const [actionError, setActionError] = useState<string>();

  const skills = [...(load.data ?? [])].sort((a, b) => (a.name ?? "").localeCompare(b.name ?? ""));
  const target = editing?.org === org.slug ? editing.target : undefined;
  const formOpen = target !== undefined;
  const filter = useTableFilter(skills, {
    noun: "skills",
    text: (s) => [s.name, s.description],
    facets: [
      {
        key: "used",
        label: "Rules",
        options: [
          { value: "yes", label: "Used by a rule", test: (s) => (s.ruleCount ?? 0) > 0 },
          { value: "no", label: "Unused", test: (s) => (s.ruleCount ?? 0) === 0 },
        ],
      },
    ],
  });

  async function saved() {
    await load.reload();
    setEditing(undefined);
  }

  async function remove(s: Skill) {
    if (!s.id) return;
    setActionError(undefined);
    try {
      await api.deleteSkill(org.slug, s.id);
      await load.reload();
    } catch (err) {
      setActionError(`Could not delete ${s.name}: ${errorMessage(err)}`);
    }
  }

  const newButton = canManage && !formOpen && (
    <button type="button" className="btn btn-primary" onClick={() => setEditing({ org: org.slug, target: "new" })}>
      New skill
    </button>
  );

  return (
    <>
      <PageHeader
        title="Skills"
        description="Reference material for the reviewer."
        actions={skills.length > 0 ? newButton : undefined}
      />
      <p className="muted">
        Coding standards, architecture notes, checklists. The main file is <code>SKILL.md</code>. Attach skills to
        pull requests with a rule.
      </p>

      {actionError && <ErrorBanner message={actionError} />}
      {load.error && <ErrorBanner message={load.error} onRetry={() => void load.reload()} />}

      {target === "new" && <SkillForm org={org.slug} skill={undefined} onSaved={saved} onCancel={() => setEditing(undefined)} />}
      {target !== undefined && target !== "new" && (
        <EditSkill key={target} org={org.slug} id={target} onSaved={saved} onCancel={() => setEditing(undefined)} />
      )}

      {load.loading ? (
        <Loading label="Loading skills" />
      ) : skills.length === 0 ? (
        !load.error &&
        !formOpen && (
          <div className="empty">
            <h2>No skills yet</h2>
            <p className="muted">
              Write down the conventions the reviewer cannot infer from the code, then attach the skill to a rule.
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
                    <th scope="col">Description</th>
                    <th scope="col" className="num">
                      Files
                    </th>
                    <th scope="col" className="num">
                      Size
                    </th>
                    <th scope="col">Version</th>
                    <th scope="col">Rules</th>
                    {canManage && (
                      <th scope="col">
                        <span className="visually-hidden">Actions</span>
                      </th>
                    )}
                  </tr>
                </thead>
                <tbody>
                  {filter.rows.map((s) => (
                    <tr key={s.id}>
                      <th scope="row">{s.name}</th>
                      <td>{s.description || <span className="muted">—</span>}</td>
                      <td className="num">{s.fileCount ?? 0}</td>
                      <td className="num">{formatBytes(s.totalBytes ?? 0)}</td>
                      <td title={formatDateTime(s.updatedAt, "")}>
                        v{s.version ?? 1} <span className="muted">· {timeAgo(s.updatedAt, "—")}</span>
                      </td>
                      <td className="muted">{usedBy(s.ruleCount)}</td>
                      {canManage && (
                        <td className="row-actions">
                          <button
                            type="button"
                            className="btn btn-small"
                            onClick={() => s.id && setEditing({ org: org.slug, target: s.id })}
                          >
                            Edit
                          </button>
                          <ConfirmButton
                            label="Delete"
                            confirmLabel={(s.ruleCount ?? 0) > 0 ? "Delete and detach from its rules" : "Delete skill"}
                            onConfirm={() => remove(s)}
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
    </>
  );
}
