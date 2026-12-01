import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { api, type Connection, type Digest, type DigestFormat, type DigestRepository, type DigestSpec } from "../api";
import { errorMessage } from "../api/client";
import { ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";

const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const INTERVALS = [
  { hours: 1, label: "Every hour" },
  { hours: 2, label: "Every 2 hours" },
  { hours: 4, label: "Every 4 hours" },
  { hours: 8, label: "Every 8 hours" },
  { hours: 12, label: "Every 12 hours" },
  { hours: 24, label: "Every day" },
];
const DAY = 24 * 3600;
const FORMAT_LABEL: Record<string, string> = {
  DIGEST_FORMAT_JSON: "JSON",
  DIGEST_FORMAT_SLACK: "Slack",
  DIGEST_FORMAT_DISCORD: "Discord",
};

/** What a new digest starts with: a prompt that works as it is and shows what can be said. */
const DEFAULT_PROMPT = `Tell me what needs me, one line each, most urgent first.

Always include: reviews asked of me, replies to my comments, mentions, and anything on my own pull requests (failed checks, changes requested).
Skip: bots such as dependabot and renovate, release and version-bump pull requests, and drafts unless I was asked to review them.
New issues: only when they describe a bug, a crash or a regression; skip questions and feature requests.
Reminders: say how long something has been waiting. Stale pull requests once a day, not more often.
Style: plain English, name people by their login, no praise, no summary of the change itself.`;

const KIND_LABEL: Record<string, string> = {
  opened: "Opened",
  review_requested: "Review requested",
  mentioned: "Mentioned",
  assigned: "Assigned",
  replied: "Reply",
  pushed: "Pushed",
  checks_failed: "Checks failed",
  changes_requested: "Changes requested",
  waiting: "Waiting on you",
  stale: "No review",
};

/**
 * The repositories as the form edits them: one per line, "owner/name" followed
 * by what to add beyond what involves you: "new prs", "new issues",
 * "unreviewed prs", separated by commas.
 */
function repositoriesText(repos: DigestRepository[] | undefined): string {
  return (repos ?? [])
    .map((r) => {
      const extras = [r.allPullRequests && "new prs", r.allIssues && "new issues", r.unreviewedPullRequests && "unreviewed prs"].filter(Boolean);
      return extras.length ? `${r.fullName}: ${extras.join(", ")}` : (r.fullName ?? "");
    })
    .join("\n");
}

function parseRepositories(text: string): DigestRepository[] {
  const out: DigestRepository[] = [];
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const colon = line.indexOf(":");
    const name = (colon < 0 ? line : line.slice(0, colon)).trim();
    const extras = (colon < 0 ? "" : line.slice(colon + 1))
      .split(",")
      .map((e) => e.trim().toLowerCase().replace(/[\s_-]+/g, " "))
      .filter(Boolean);
    const has = (...words: string[]) => extras.some((e) => words.includes(e));
    out.push({
      fullName: name,
      allPullRequests: has("new prs", "prs", "pull requests", "new pull requests", "all"),
      allIssues: has("new issues", "issues", "all"),
      unreviewedPullRequests: has("unreviewed prs", "unreviewed", "unreviewed pull requests", "all"),
    });
  }
  return out;
}

function scheduleText(d: Digest): string {
  const s = d.spec?.schedule;
  if (!s) return "—";
  if (s.intervalSeconds) {
    const hours = s.intervalSeconds / 3600;
    return hours === 24 ? "every day" : hours === 1 ? "every hour" : `every ${hours} hours`;
  }
  const days = (s.weekdays ?? []).map((w) => WEEKDAYS[w] ?? w);
  const when = days.length === 7 ? "every day" : days.length === 5 && !days.includes("Sat") && !days.includes("Sun") ? "Mon–Fri" : days.join(", ");
  return `at ${(s.times ?? []).join(", ")} ${when} (${s.timeZone || "UTC"})`;
}

function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

function DigestForm({
  org,
  accounts,
  digest,
  onSaved,
  onCancel,
}: {
  org: string;
  accounts: Connection[];
  /** The digest being edited, or undefined when adding one. */
  digest: Digest | undefined;
  onSaved: () => Promise<void>;
  onCancel: () => void;
}) {
  const spec = digest?.spec;
  const [name, setName] = useState(spec?.name ?? "");
  const [connectionId, setConnectionId] = useState(spec?.connectionId ?? accounts[0]?.id ?? "");
  const [login, setLogin] = useState(spec?.login ?? "");
  const [repositories, setRepositories] = useState(repositoriesText(spec?.repositories));
  const [prompt, setPrompt] = useState(digest ? (spec?.prompt ?? "") : DEFAULT_PROMPT);
  const [mode, setMode] = useState<"interval" | "times">(spec?.schedule?.intervalSeconds ? "interval" : "times");
  const [intervalHours, setIntervalHours] = useState(spec?.schedule?.intervalSeconds ? spec.schedule.intervalSeconds / 3600 : 4);
  const [times, setTimes] = useState((spec?.schedule?.times ?? ["09:00"]).join(", "));
  const [weekdays, setWeekdays] = useState<number[]>(spec?.schedule?.weekdays ?? [1, 2, 3, 4, 5]);
  const [timeZone, setTimeZone] = useState(spec?.schedule?.timeZone || browserTimeZone());
  const [staleDays, setStaleDays] = useState(spec?.staleAfterSeconds ? spec.staleAfterSeconds / DAY : 4);
  const [remindHours, setRemindHours] = useState(spec?.remindEverySeconds ? spec.remindEverySeconds / 3600 : 24);
  const [webhookUrl, setWebhookUrl] = useState(spec?.webhookUrl ?? "");
  const [webhookSecret, setWebhookSecret] = useState("");
  const [format, setFormat] = useState<DigestFormat>(
    spec?.format === "DIGEST_FORMAT_SLACK" || spec?.format === "DIGEST_FORMAT_DISCORD" ? spec.format : "DIGEST_FORMAT_JSON",
  );
  const [enabled, setEnabled] = useState(spec?.enabled ?? true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();

  const account = accounts.find((a) => a.id === connectionId);
  const valid = name.trim() !== "" && connectionId !== "" && parseRepositories(repositories).length > 0;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!valid) return;
    setBusy(true);
    setError(undefined);
    const body: DigestSpec = {
      name: name.trim(),
      connectionId,
      login: login.trim(),
      repositories: parseRepositories(repositories),
      prompt,
      schedule:
        mode === "interval"
          ? { intervalSeconds: intervalHours * 3600, times: [], weekdays: [], timeZone }
          : {
              intervalSeconds: 0,
              times: times
                .split(",")
                .map((t) => t.trim())
                .filter(Boolean),
              weekdays,
              timeZone,
            },
      staleAfterSeconds: Math.round(staleDays * DAY),
      remindEverySeconds: Math.round(remindHours * 3600),
      webhookUrl: webhookUrl.trim(),
      webhookSecret,
      format,
      enabled,
    };
    try {
      if (digest?.id) await api.updateDigest(org, digest.id, body);
      else await api.createDigest(org, body);
      setWebhookSecret("");
      await onSaved();
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  }

  return (
    <form className="panel form form-wide" onSubmit={submit} autoComplete="off" aria-label={digest ? `Edit digest ${spec?.name}` : "Add digest"}>
      <h2>{digest ? `Edit ${spec?.name}` : "Add digest"}</h2>
      {error && <ErrorBanner message={error} />}
      <label className="field">
        <span className="field-label">Name</span>
        <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Upstream mornings" required autoFocus />
      </label>
      <label className="field">
        <span className="field-label">Read GitHub as</span>
        <select value={connectionId} onChange={(e) => setConnectionId(e.target.value)} required>
          {accounts.map((a) => (
            <option key={a.id} value={a.id}>
              {a.githubUser?.login ?? a.name}
            </option>
          ))}
        </select>
        <span className="field-hint">A personal access token sees the repositories you see, including upstream ones where no app is installed.</span>
      </label>
      <label className="field">
        <span className="field-label">About</span>
        <input
          value={login}
          onChange={(e) => setLogin(e.target.value)}
          placeholder={account?.githubUser?.login ?? "GitHub login"}
          autoCapitalize="none"
          spellCheck={false}
        />
        <span className="field-hint">The GitHub login whose attention the digest is about. Empty means the account above.</span>
      </label>
      <label className="field">
        <span className="field-label">Repositories</span>
        <textarea
          value={repositories}
          onChange={(e) => setRepositories(e.target.value)}
          rows={4}
          placeholder={"my-org/my-service: new prs, new issues, unreviewed prs\nupstream/project"}
          spellCheck={false}
          required
        />
        <span className="field-hint">
          One repository per line, as <code>owner/name</code>. Every repository tells you about what involves you: reviews asked of you,
          mentions, replies in your threads, your own pull requests. After a colon, add what else to hear about: <code>new prs</code> and{" "}
          <code>new issues</code> for everything anyone opens there, <code>unreviewed prs</code> for pull requests that have had no review
          from anyone for the stale period, and are reminded about until someone reviews them.
        </span>
      </label>
      <label className="field">
        <span className="field-label">Prompt</span>
        <textarea value={prompt} onChange={(e) => setPrompt(e.target.value)} rows={8} />
        <span className="field-hint">
          What to keep, what to leave out and how to say it; the reviewer phrases each item from this. The text above works as it is: edit it
          to your taste.
        </span>
      </label>

      <fieldset className="field">
        <legend className="field-label">Schedule</legend>
        <label className="choice">
          <input type="radio" name="schedule" checked={mode === "interval"} onChange={() => setMode("interval")} />
          <span>At an interval</span>
        </label>
        {mode === "interval" && (
          <select value={intervalHours} onChange={(e) => setIntervalHours(Number(e.target.value))}>
            {INTERVALS.map((i) => (
              <option key={i.hours} value={i.hours}>
                {i.label}
              </option>
            ))}
          </select>
        )}
        <label className="choice">
          <input type="radio" name="schedule" checked={mode === "times"} onChange={() => setMode("times")} />
          <span>At times of day</span>
        </label>
        {mode === "times" && (
          <>
            <label className="field">
              <span className="field-label">Times</span>
              <input value={times} onChange={(e) => setTimes(e.target.value)} placeholder="09:00, 14:00" spellCheck={false} />
              <span className="field-hint">HH:MM, separated by commas.</span>
            </label>
            <div className="choice-row">
              {WEEKDAYS.map((label, w) => (
                <label key={w} className="choice">
                  <input
                    type="checkbox"
                    checked={weekdays.includes(w)}
                    onChange={(e) => setWeekdays((prev) => (e.target.checked ? [...prev, w].sort() : prev.filter((x) => x !== w)))}
                  />
                  <span>{label}</span>
                </label>
              ))}
            </div>
          </>
        )}
        <label className="field">
          <span className="field-label">Time zone</span>
          <input value={timeZone} onChange={(e) => setTimeZone(e.target.value)} placeholder="Europe/Vilnius" spellCheck={false} />
        </label>
      </fieldset>

      <div className="form-row">
        <label className="field field-narrow">
          <span className="field-label">Stale after (days)</span>
          <input type="number" min={1} max={90} step={1} value={staleDays} onChange={(e) => setStaleDays(Number(e.target.value))} />
          <span className="field-hint">A pull request nobody reviewed for this long.</span>
        </label>
        <label className="field field-narrow">
          <span className="field-label">Remind every (hours)</span>
          <input type="number" min={1} max={720} step={1} value={remindHours} onChange={(e) => setRemindHours(Number(e.target.value))} />
          <span className="field-hint">How often something still waiting is said again.</span>
        </label>
      </div>

      <label className="field">
        <span className="field-label">Webhook URL</span>
        <input
          type="url"
          value={webhookUrl}
          onChange={(e) => setWebhookUrl(e.target.value)}
          placeholder="https://hooks.slack.com/services/… or https://discord.com/api/webhooks/…"
          autoCapitalize="none"
          spellCheck={false}
        />
        <span className="field-hint">Where the message goes. Empty keeps it here, on this page and under Runs.</span>
      </label>
      <fieldset className="field">
        <legend className="field-label">Format</legend>
        <label className="choice">
          <input type="radio" name="format" checked={format === "DIGEST_FORMAT_JSON"} onChange={() => setFormat("DIGEST_FORMAT_JSON")} />
          <span>
            JSON <span className="muted">(items with links, signed with the secret)</span>
          </span>
        </label>
        <label className="choice">
          <input type="radio" name="format" checked={format === "DIGEST_FORMAT_SLACK"} onChange={() => setFormat("DIGEST_FORMAT_SLACK")} />
          <span>
            Slack <span className="muted">(also Mattermost incoming webhooks)</span>
          </span>
        </label>
        <label className="choice">
          <input type="radio" name="format" checked={format === "DIGEST_FORMAT_DISCORD"} onChange={() => setFormat("DIGEST_FORMAT_DISCORD")} />
          <span>
            Discord <span className="muted">(one message of at most 2000 characters)</span>
          </span>
        </label>
      </fieldset>
      <label className="field">
        <span className="field-label">Webhook secret</span>
        <input
          type="password"
          value={webhookSecret}
          onChange={(e) => setWebhookSecret(e.target.value)}
          autoComplete="off"
          spellCheck={false}
          placeholder={digest?.hasWebhookSecret ? "Leave empty to keep the current secret" : "Optional"}
        />
        <span className="field-hint">
          Signs each request as GitHub signs its webhooks: <code>X-Reagent-Signature-256: sha256=…</code> over the body. Stored encrypted.
        </span>
      </label>
      <label className="choice">
        <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        <span>Enabled</span>
      </label>
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={busy || !valid}>
          {busy ? "Saving…" : digest ? "Save digest" : "Add digest"}
        </button>
        <button type="button" className="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** What a digest has said and its deliveries, loaded when opened. */
function DigestDetails({ org, digest, orgPath }: { org: string; digest: Digest; orgPath: string }) {
  const id = digest.id ?? "";
  const items = useLoad(`digest-items:${org}:${id}`, () => api.listDigestItems(org, id));
  const deliveries = useLoad(`digest-deliveries:${org}:${id}`, () => api.listDigestDeliveries(org, id));
  const said = (items.data ?? []).filter((i) => i.lastSentAt);
  const reminding = said.filter((i) => i.kind === "waiting" || i.kind === "stale");
  return (
    <div className="panel" aria-label={`Details of ${digest.spec?.name}`}>
      <p className="muted">
        Everything before {formatDateTime(digest.cursorAt)} has been read.
        {reminding.length > 0 && ` Still reminding about ${reminding.length} ${reminding.length === 1 ? "thing" : "things"}.`}{" "}
        <Link to={`${orgPath}/runs`}>All runs</Link>
      </p>
      <h3 className="section-title">Said</h3>
      {items.error && <ErrorBanner message={items.error} onRetry={() => void items.reload()} />}
      {items.loading ? (
        <Loading label="Loading items" />
      ) : said.length === 0 ? (
        <p className="empty-inline">Nothing said yet.</p>
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">What</th>
                <th scope="col">About</th>
                <th scope="col">Line</th>
                <th scope="col">Last said</th>
              </tr>
            </thead>
            <tbody>
              {said.slice(0, 50).map((i) => (
                <tr key={i.key}>
                  <td>
                    <span className="chip">{KIND_LABEL[i.kind ?? ""] ?? i.kind}</span>
                  </td>
                  <th scope="row">
                    <a href={i.url} target="_blank" rel="noreferrer">
                      {i.repository}#{i.number}
                    </a>{" "}
                    <span className="muted">{i.title}</span>
                  </th>
                  <td>{i.text}</td>
                  <td title={formatDateTime(i.lastSentAt, "")}>{timeAgo(i.lastSentAt, "—")}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <h3 className="section-title">Deliveries</h3>
      {deliveries.error && <ErrorBanner message={deliveries.error} onRetry={() => void deliveries.reload()} />}
      {deliveries.loading ? (
        <Loading label="Loading deliveries" />
      ) : (deliveries.data ?? []).length === 0 ? (
        <p className="empty-inline">{digest.spec?.webhookUrl ? "Nothing delivered yet." : "No webhook: the message is only shown here."}</p>
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">When</th>
                <th scope="col">Attempt</th>
                <th scope="col">Answer</th>
                <th scope="col">Run</th>
              </tr>
            </thead>
            <tbody>
              {(deliveries.data ?? []).slice(0, 30).map((d) => (
                <tr key={d.id}>
                  <td title={formatDateTime(d.sentAt, "")}>{timeAgo(d.sentAt, "—")}</td>
                  <td className="num">{d.attempt}</td>
                  <td>
                    {d.error ? (
                      <span className="status-detail status-detail-failed">{d.error}</span>
                    ) : (
                      <span>
                        {d.statusCode} <span className="muted mono-small">{d.response}</span>
                      </span>
                    )}
                  </td>
                  <td>{d.runId && <Link to={`${orgPath}/runs/${encodeURIComponent(d.runId)}`}>Run</Link>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}

export function Digests() {
  const org = useOrg();
  const canManage = org.role === "ROLE_OWNER" || org.role === "ROLE_ADMIN";
  const orgPath = `/orgs/${encodeURIComponent(org.slug)}`;
  const load = useLoad(`digests:${org.slug}`, () => api.listDigests(org.slug), 10000);
  const connections = useLoad(`digest-connections:${org.slug}`, () => api.listConnections(org.slug));
  const accounts = (connections.data?.connections ?? []).filter((c) => c.githubUser);
  const [editing, setEditing] = useState<{ org: string; target: string }>();
  const [open, setOpen] = useState<string>();
  const [busyId, setBusyId] = useState<string>();
  const [notice, setNotice] = useState<string>();
  const [actionError, setActionError] = useState<string>();

  const digests = load.data ?? [];
  const target = editing?.org === org.slug ? editing.target : undefined;
  const edited = target && target !== "new" ? digests.find((d) => d.id === target) : undefined;
  const formOpen = target === "new" || edited !== undefined;

  async function act(id: string, what: string, fn: () => Promise<unknown>) {
    setBusyId(id);
    setActionError(undefined);
    setNotice(undefined);
    try {
      await fn();
      await load.reload();
    } catch (err) {
      setActionError(`Could not ${what}: ${errorMessage(err)}`);
    } finally {
      setBusyId(undefined);
    }
  }

  async function runNow(d: Digest) {
    await act(d.id ?? "", `run ${d.spec?.name}`, async () => {
      const resp = await api.runDigest(org.slug, d.id ?? "");
      // The look goes on in the background; this list polls and shows its
      // outcome as the digest's last run or last error.
      setNotice(`${d.spec?.name}: ${resp.message ?? "looking"}.`);
    });
  }

  const addButton = canManage && !formOpen && accounts.length > 0 && (
    <button type="button" className="btn btn-primary" onClick={() => setEditing({ org: org.slug, target: "new" })}>
      Add digest
    </button>
  );

  return (
    <>
      <PageHeader
        title="Digests"
        description="GitHub notifications with an AI filter: what actually needs you, as a short to-do list, on your schedule."
        actions={digests.length > 0 ? addButton || undefined : undefined}
      />
      <p className="muted">
        Name any repositories, yours or upstream, and say what matters to you. The digest visits them on its schedule and reads what happened
        with your personal access token: no watching, no GitHub notifications involved. You get one message with the things to act on: a review
        someone asked of you, a reply waiting for your answer, your pull request with a red check, a pull request nobody has looked at. Send it
        to Slack or any webhook, or just read it here.
      </p>

      {notice && (
        <div className="banner banner-ok" role="status">
          {notice}
        </div>
      )}
      {actionError && <ErrorBanner message={actionError} />}
      {load.error && <ErrorBanner message={load.error} onRetry={() => void load.reload()} />}
      {connections.error && <ErrorBanner message={connections.error} onRetry={() => void connections.reload()} />}

      {formOpen && (
        <DigestForm
          key={target}
          org={org.slug}
          accounts={accounts}
          digest={edited}
          onSaved={async () => {
            await load.reload();
            setEditing(undefined);
          }}
          onCancel={() => setEditing(undefined)}
        />
      )}

      {load.loading || connections.loading ? (
        <Loading label="Loading digests" />
      ) : digests.length === 0 ? (
        !load.error &&
        !formOpen && (
          <div className="empty">
            <h2>No digests</h2>
            {accounts.length === 0 ? (
              <p className="muted">
                A digest reads GitHub as you. Connect a personal access token under <Link to={`${orgPath}/github-apps`}>GitHub Apps</Link> first.
              </p>
            ) : (
              <p className="muted">Name the repositories to visit, say what you want to hear about, and where to send it.</p>
            )}
            {addButton}
            {!canManage && <p className="muted">Admins only.</p>}
          </div>
        )
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th scope="col">Digest</th>
                <th scope="col">Repositories</th>
                <th scope="col">Schedule</th>
                <th scope="col">Next</th>
                <th scope="col">Last sent</th>
                <th scope="col">
                  <span className="visually-hidden">Actions</span>
                </th>
              </tr>
            </thead>
            {digests.map((d) => {
              const id = d.id ?? "";
              const busy = busyId !== undefined;
              const repos = d.spec?.repositories ?? [];
              return (
                <tbody key={id}>
                  <tr>
                    <th scope="row">
                      <span className="run-title">
                        <span>
                          {d.spec?.name} {!d.spec?.enabled && <span className="chip">Off</span>}
                        </span>
                        <span className="run-title-text muted">
                          about {d.spec?.login}
                          {d.spec?.webhookUrl ? ` · ${FORMAT_LABEL[d.spec.format ?? ""] ?? "JSON"} webhook` : " · shown here only"}
                        </span>
                      </span>
                      {d.lookedAt && (
                        <div className={`status-detail${d.lastError ? " status-detail-failed" : ""}`}>
                          Last look {timeAgo(d.lookedAt)}: {d.lastOutcome || d.lastError || "done"}
                        </div>
                      )}
                    </th>
                    <td>
                      {repos.length} {repos.length === 1 ? "repository" : "repositories"}
                      {repos.some((r) => r.allPullRequests || r.allIssues || r.unreviewedPullRequests) && (
                        <span className="muted"> (some beyond what involves you)</span>
                      )}
                    </td>
                    <td>{scheduleText(d)}</td>
                    <td title={formatDateTime(d.nextDueAt, "")}>{d.spec?.enabled ? timeAgo(d.nextDueAt, "—") : "—"}</td>
                    <td title={formatDateTime(d.lastSentAt, "")}>
                      {d.lastRunId ? (
                        <Link to={`${orgPath}/runs/${encodeURIComponent(d.lastRunId)}`}>{timeAgo(d.lastSentAt, "never")}</Link>
                      ) : (
                        timeAgo(d.lastSentAt, "never")
                      )}
                    </td>
                    <td className="row-actions">
                      <button type="button" className="btn btn-small" onClick={() => setOpen(open === id ? undefined : id)}>
                        {open === id ? "Hide" : "Details"}
                      </button>
                      {canManage && (
                        <>
                          <button type="button" className="btn btn-small" disabled={busy} onClick={() => void runNow(d)}>
                            {busyId === id ? "Looking…" : "Run now"}
                          </button>
                          <button type="button" className="btn btn-small" disabled={busy} onClick={() => setEditing({ org: org.slug, target: id })}>
                            Edit
                          </button>
                          <ConfirmButton
                            label="Delete"
                            confirmLabel="Delete (with its runs)"
                            disabled={busy}
                            onConfirm={() => act(id, `delete ${d.spec?.name}`, () => api.deleteDigest(org.slug, id))}
                          />
                        </>
                      )}
                    </td>
                  </tr>
                  {open === id && (
                    <tr>
                      <td colSpan={6}>
                        <DigestDetails org={org.slug} digest={d} orgPath={orgPath} />
                      </td>
                    </tr>
                  )}
                </tbody>
              );
            })}
          </table>
        </div>
      )}
    </>
  );
}
