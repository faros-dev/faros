import { useEffect, useMemo, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import { Link, NavLink, useSearchParams } from "react-router-dom";
import { api, type Item, type ItemKind, type ItemState, type SavedView, type SavedViewPage, type TrackedRepository } from "../api";
import { errorMessage } from "../api/client";
import { ErrorBanner, Loading } from "../components/ui";
import { MultiPill, SinglePill, Swatch, type PillOption } from "../components/pill";
import { formatDateTime, parseTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";
import { useOrg } from "../lib/useOrg";
import {
  BUILT_IN_VIEWS,
  EMPTY,
  GROUPS,
  ME,
  NOBODY,
  REVIEW_LABELS,
  REVIEW_ORDER,
  SORTS,
  VIEWS_CHANGED,
  avatarURL,
  facetCounts,
  filtersQuery,
  groupItems,
  isView,
  labelNames,
  labelStyle,
  matches,
  narrowingQuery,
  parseFilters,
  reviewKey,
  sortItems,
  waitsOn,
  type Filters,
  type Me,
  type TrackerPage,
} from "../lib/tracker";

/** How often the open items are read again while the page is open. */
const POLL_MS = 60_000;

export function Issues() {
  return <Tracker page="issues" />;
}

export function PullRequests() {
  return <Tracker page="pulls" />;
}

const PAGES: Record<TrackerPage, { title: string; kind: ItemKind; savedPage: SavedViewPage; noun: string }> = {
  issues: { title: "Issues", kind: "ITEM_KIND_ISSUE", savedPage: "SAVED_VIEW_PAGE_ISSUES", noun: "issues" },
  pulls: {
    title: "Pull requests",
    kind: "ITEM_KIND_PULL_REQUEST",
    savedPage: "SAVED_VIEW_PAGE_PULL_REQUESTS",
    noun: "pull requests",
  },
};

const STATES: Record<TrackerPage, { value: string; label: string }[]> = {
  issues: [
    { value: "open", label: "Open" },
    { value: "closed", label: "Closed" },
  ],
  pulls: [
    { value: "open", label: "Open" },
    { value: "draft", label: "Draft" },
    { value: "merged", label: "Merged" },
    { value: "closed", label: "Closed" },
  ],
};

/** Which stored states a choice on the page reads. Drafts are open pull requests. */
function apiStates(state: string): ItemState[] {
  if (state === "closed") return ["ITEM_STATE_CLOSED"];
  if (state === "merged") return ["ITEM_STATE_MERGED"];
  return ["ITEM_STATE_OPEN"];
}

const CREATED = [
  { value: "", label: "Any time" },
  { value: "1d", label: "Last 24 hours" },
  { value: "7d", label: "Last 7 days" },
  { value: "30d", label: "Last 30 days" },
  { value: "90d", label: "Last 90 days" },
];
const UPDATED = [
  { value: "", label: "Any time" },
  { value: "1d", label: "Last 24 hours" },
  { value: "7d", label: "Last 7 days" },
  { value: "-14d", label: "Not in 14 days" },
  { value: "-30d", label: "Not in 30 days" },
  { value: "-90d", label: "Not in 90 days" },
];

/** Filters that mean the same on both pages, kept when switching between them. */
const SHARED_KEYS = ["q", "repo", "label", "nolabel", "author", "assignee"];

function Tracker({ page }: { page: TrackerPage }) {
  const org = useOrg();
  const meta = PAGES[page];
  const [params, setParams] = useSearchParams();
  const f = useMemo(() => parseFilters(params), [params]);
  const states = apiStates(f.state);
  const load = useLoad(`items:${org.slug}:${page}:${states.join()}`, () => api.listItems(org.slug, meta.kind, states), POLL_MS);
  const views = useLoad(`saved-views:${org.slug}`, () => api.listSavedViews(org.slug));

  const me: Me = useMemo(
    () => new Set((load.data?.viewerLogins ?? []).map((l) => l.toLowerCase())),
    [load.data?.viewerLogins],
  );
  const items = useMemo(() => load.data?.items ?? [], [load.data]);
  const repos = load.data?.repositories ?? [];
  // One clock for a render, so every row agrees on what "7 days" means.
  const now = useMemo(() => Date.now(), [load.data, params]); // eslint-disable-line react-hooks/exhaustive-deps

  const visible = useMemo(
    () => sortItems(items.filter((it) => matches(it, f, me, now)), f.sort),
    [items, f, me, now],
  );
  const groups = useMemo(() => groupItems(visible, f.group), [visible, f.group]);
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());

  const [actionError, setActionError] = useState<string>();
  const searchRef = useRef<HTMLInputElement>(null);
  const [selected, setSelected] = useState(-1);

  /** Changes the filters. Typing replaces the history entry; choosing adds one, so Back undoes it. */
  function update(change: Partial<Filters>, replace = false) {
    setParams(new URLSearchParams(filtersQuery({ ...f, ...change })), { replace });
    setSelected(-1);
  }

  // Rows in the order they are shown, for the keyboard.
  const flat = useMemo(
    () => groups.flatMap((g) => (collapsed.has(g.key) ? [] : g.items.map((it) => ({ it, group: g.key })))),
    [groups, collapsed],
  );

  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      const target = e.target as HTMLElement;
      const typing = target.closest("input, textarea, select, [contenteditable=true]");
      if (typing) {
        if (e.key === "Escape" && target === searchRef.current) searchRef.current?.blur();
        return;
      }
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === "/") {
        e.preventDefault();
        searchRef.current?.focus();
      } else if (e.key === "j" || e.key === "k") {
        e.preventDefault();
        setSelected((s) => {
          const next = e.key === "j" ? Math.min(s + 1, flat.length - 1) : Math.max(s - 1, 0);
          document.querySelector(`[data-row="${next}"]`)?.scrollIntoView({ block: "nearest" });
          return next;
        });
      } else if ((e.key === "o" || e.key === "Enter") && selected >= 0 && flat[selected]) {
        e.preventDefault();
        window.open(flat[selected].it.htmlUrl, "_blank", "noreferrer");
      } else if (e.key === "Escape") {
        setSelected(-1);
      }
    }
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [flat, selected]);

  // ---- facets ----

  const facet = (key: Parameters<typeof facetCounts>[4], valuesOf: (it: Item) => string[]) =>
    facetCounts(items, f, me, now, key, valuesOf);

  function people(counts: Map<string, number>, chosen: string[], extra: PillOption[] = []): PillOption[] {
    const opts: PillOption[] = [...extra];
    const seen = new Set(opts.map((o) => o.value.toLowerCase()));
    for (const [login, count] of counts) {
      if (seen.has(login.toLowerCase())) continue;
      seen.add(login.toLowerCase());
      opts.push({ value: login, count, lead: <img className="pill-avatar" src={avatarURL(login)} alt="" loading="lazy" /> });
    }
    for (const c of chosen) if (!seen.has(c.toLowerCase())) opts.push({ value: c, count: 0 });
    return opts;
  }
  const meOption = (count: number): PillOption => ({ value: ME, label: "Me", count, pinned: true });
  const countMe = (key: Parameters<typeof facetCounts>[4], logins: (it: Item) => string[]) =>
    items.filter((it) => matches(it, f, me, now, key) && logins(it).some((l) => me.has(l.toLowerCase()))).length;

  const repoCounts = facet("repo", (it) => [it.repository ?? ""]);
  const repoOptions: PillOption[] = repos.map((r) => ({ value: r.fullName ?? "", count: repoCounts.get(r.fullName ?? "") ?? 0 }));
  // A whole GitHub organization at once.
  const owners = [...new Set(repos.map((r) => (r.fullName ?? "").split("/")[0]))].filter(Boolean);
  if (owners.length > 1) {
    for (const o of owners) {
      const n = [...repoCounts].filter(([name]) => name.startsWith(`${o}/`)).reduce((a, [, c]) => a + c, 0);
      repoOptions.push({ value: `${o}/*`, label: `${o}/*`, count: n, pinned: true });
    }
  }
  for (const r of f.repo) if (!repoOptions.some((o) => o.value === r)) repoOptions.push({ value: r, count: 0 });

  const labelColors = new Map<string, string | undefined>();
  for (const it of items) for (const l of it.labels ?? []) if (l.name) labelColors.set(l.name, l.color);
  const labelCounts = facet("label", labelNames);
  const labelOptions: PillOption[] = [...labelColors.keys()].map((name) => ({
    value: name,
    count: labelCounts.get(name) ?? 0,
    lead: <Swatch style={labelStyle(labelColors.get(name)) as CSSProperties} />,
  }));

  const authorCounts = facet("author", (it) => (it.author ? [it.author] : []));
  const assigneeCounts = facet("assignee", (it) => it.assignees ?? []);
  const unassigned = items.filter((it) => matches(it, f, me, now, "assignee") && (it.assignees ?? []).length === 0).length;
  const requestedCounts = facet("requested", (it) => [
    ...(it.requestedReviewers ?? []),
    ...(it.requestedTeams ?? []).map((t) => `team:${t}`),
  ]);
  const reviewerCounts = facet("reviewer", (it) => (it.reviews ?? []).map((r) => r.login ?? "").filter(Boolean));
  const reviewCounts = facet("review", (it) => [reviewKey(it)]);

  // ---- summary ----

  const openItems = f.state === "open" || f.state === "draft" ? items : [];
  const summary = (() => {
    if (load.loading) return "";
    if (openItems.length === 0) return `${items.length} ${f.state} in the last 90 days`;
    if (page === "pulls") {
      const waiting = openItems.filter((it) => waitsOn(it, me)).length;
      const ready = openItems.filter((it) => it.reviewState === "REVIEW_STATE_READY").length;
      return [`${openItems.length} open`, waiting > 0 && `${waiting} waiting on you`, ready > 0 && `${ready} ready to merge`]
        .filter(Boolean)
        .join(" · ");
    }
    const week = now - 7 * 24 * 3600 * 1000;
    const fresh = openItems.filter((it) => (parseTime(it.createdAt)?.getTime() ?? 0) >= week).length;
    const nobody = openItems.filter((it) => (it.assignees ?? []).length === 0).length;
    return [`${openItems.length} open`, fresh > 0 && `${fresh} new this week`, `${nobody} unassigned`].filter(Boolean).join(" · ");
  })();

  // ---- views ----

  const saved = (views.data ?? []).filter((v) => v.page === meta.savedPage);
  const query = filtersQuery(f);
  const narrowed = narrowingQuery(f) !== narrowingQuery(EMPTY);
  const matchesSaved = saved.some((v) => v.query === query);
  const [naming, setNaming] = useState(false);

  async function saveView(name: string) {
    setActionError(undefined);
    try {
      await api.createSavedView(org.slug, { page: meta.savedPage, name, query, pinned: true });
      setNaming(false);
      await views.reload();
      window.dispatchEvent(new Event(VIEWS_CHANGED));
    } catch (err) {
      setActionError(`Could not save the view: ${errorMessage(err)}`);
    }
  }

  async function changeView(v: SavedView, change: { pinned?: boolean } | "delete") {
    setActionError(undefined);
    try {
      if (change === "delete") await api.deleteSavedView(org.slug, v.id ?? "");
      else await api.updateSavedView(org.slug, v.id ?? "", change);
      await views.reload();
      window.dispatchEvent(new Event(VIEWS_CHANGED));
    } catch (err) {
      setActionError(`Could not change the view ${v.name}: ${errorMessage(err)}`);
    }
  }

  // ---- render ----

  const shared = new URLSearchParams();
  for (const k of SHARED_KEYS) for (const v of params.getAll(k)) shared.append(k, v);

  const tokens = activeTokens(f, page, update);
  const noRepos = !load.loading && repos.length === 0;
  const neverSynced = repos.length > 0 && repos.every((r) => !parseTime(r.syncedAt));

  return (
    <>
      <header className="page-header tracker-header">
        <div>
          <nav className="page-tabs" aria-label="Issues and pull requests">
            <NavLink to={`/orgs/${encodeURIComponent(org.slug)}/issues${shared.size ? `?${shared}` : ""}`}>Issues</NavLink>
            <NavLink to={`/orgs/${encodeURIComponent(org.slug)}/pulls${shared.size ? `?${shared}` : ""}`}>Pull requests</NavLink>
          </nav>
          <h1 className="visually-hidden">{meta.title}</h1>
          <p className="muted tracker-summary" role="status">
            {summary || " "}
          </p>
        </div>
        {repos.length > 0 && <SyncStatus org={org.slug} repos={repos} onSynced={load.reload} />}
      </header>

      {load.error && <ErrorBanner message={load.error} onRetry={() => void load.reload()} />}
      {actionError && <ErrorBanner message={actionError} />}
      {load.data?.truncated && (
        <p className="banner banner-warn">Only the {items.length} most recently updated are shown. Narrow the state or the repositories.</p>
      )}

      {noRepos ? (
        <div className="empty">
          <h2>No repository is tracked</h2>
          <p className="muted">
            Turn on <strong>Tracking</strong> for the repositories you want here. Their {meta.noun} are read every few
            minutes.
          </p>
          <Link className="btn btn-primary" to={`/orgs/${encodeURIComponent(org.slug)}/repositories`}>
            Choose repositories
          </Link>
        </div>
      ) : (
        <section className="tracker" aria-label={meta.title}>
          <div className="view-chips" role="group" aria-label="Views">
            {BUILT_IN_VIEWS[page].map((v) => (
              <button
                key={v.id}
                type="button"
                className="view-chip"
                aria-pressed={isView(f, v.query)}
                onClick={() =>
                  isView(f, v.query)
                    ? update({ ...EMPTY, state: f.state, group: f.group, sort: f.sort })
                    : setParams(mergeView(v.query, f), { replace: false })
                }
              >
                {v.name}
                {!load.loading && <ViewCount query={v.query} items={items} me={me} now={now} />}
              </button>
            ))}
            {saved.length > 0 && <span className="view-sep" aria-hidden="true" />}
            {saved.map((v) => (
              <span key={v.id} className="view-chip view-chip-saved" data-active={v.query === query || undefined}>
                <button type="button" className="view-chip-main" onClick={() => setParams(new URLSearchParams(v.query ?? ""))}>
                  {v.pinned && <PinIcon filled />}
                  {v.name}
                  {!load.loading && <ViewCount query={v.query ?? ""} items={items} me={me} now={now} />}
                </button>
                <span className="view-chip-tools">
                  <button
                    type="button"
                    aria-label={`${v.pinned ? "Unpin" : "Pin"} ${v.name}`}
                    title={v.pinned ? "Unpin from the navigation" : "Pin to the navigation"}
                    onClick={() => void changeView(v, { pinned: !v.pinned })}
                  >
                    <PinIcon filled={!!v.pinned} />
                  </button>
                  <button type="button" aria-label={`Delete ${v.name}`} title="Delete" onClick={() => void changeView(v, "delete")}>
                    ×
                  </button>
                </span>
              </span>
            ))}
            {narrowed && !matchesSaved && !BUILT_IN_VIEWS[page].some((v) => isView(f, v.query)) &&
              (naming ? (
                <NameView onSave={saveView} onCancel={() => setNaming(false)} />
              ) : (
                <button type="button" className="view-chip view-chip-add" onClick={() => setNaming(true)}>
                  + Save view
                </button>
              ))}
          </div>

          <div className="list-toolbar tracker-toolbar" role="search" aria-label={`Filter ${meta.noun}`}>
            <label className="search-field">
              <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" focusable="false">
                <circle cx="7" cy="7" r="4.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
                <path d="M10.5 10.5 14 14" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
              </svg>
              <span className="visually-hidden">Search {meta.noun}</span>
              <input
                ref={searchRef}
                type="search"
                value={f.q}
                onChange={(e) => update({ q: e.target.value }, true)}
                placeholder="Search title, number, people, labels"
                spellCheck={false}
              />
              {!f.q && <kbd className="search-key">/</kbd>}
            </label>
            <div className="segmented" role="group" aria-label="State">
              {STATES[page].map((s) => (
                <button key={s.value} type="button" aria-pressed={f.state === s.value} onClick={() => update({ state: s.value })}>
                  {s.label}
                </button>
              ))}
            </div>
            <MultiPill label="Repository" options={repoOptions} selected={f.repo} onChange={(repo) => update({ repo })} />
            <MultiPill
              label="Labels"
              options={labelOptions}
              selected={f.label}
              excluded={f.nolabel}
              onChange={(label) => update({ label })}
              onExclude={(nolabel) => update({ nolabel })}
              empty="No labels on these"
            />
            <MultiPill
              label="Author"
              options={people(authorCounts, f.author, [meOption(countMe("author", (it) => (it.author ? [it.author] : [])))])}
              selected={f.author}
              onChange={(author) => update({ author })}
            />
            <MultiPill
              label="Assignee"
              options={people(assigneeCounts, f.assignee, [
                meOption(countMe("assignee", (it) => it.assignees ?? [])),
                { value: NOBODY, label: "Nobody", count: unassigned, pinned: true },
              ])}
              selected={f.assignee}
              onChange={(assignee) => update({ assignee })}
            />
            {page === "pulls" && (
              <>
                <MultiPill
                  label="Review"
                  options={REVIEW_ORDER.map((k) => ({
                    value: k,
                    label: REVIEW_LABELS[k],
                    count: reviewCounts.get(k) ?? 0,
                    lead: <span className={`badge ${REVIEW_BADGE[k]}`} aria-hidden="true" />,
                  }))}
                  selected={f.review}
                  onChange={(review) => update({ review })}
                />
                <MultiPill
                  label="Requested"
                  options={people(requestedCounts, f.requested, [
                    meOption(countMe("requested", (it) => it.requestedReviewers ?? [])),
                  ]).map((o) => (o.value.startsWith("team:") ? { ...o, label: `team ${o.value.slice(5)}`, lead: undefined } : o))}
                  selected={f.requested}
                  onChange={(requested) => update({ requested })}
                />
                <MultiPill
                  label="Reviewed by"
                  options={people(reviewerCounts, f.reviewer, [
                    meOption(countMe("reviewer", (it) => (it.reviews ?? []).map((r) => r.login ?? ""))),
                  ])}
                  selected={f.reviewer}
                  onChange={(reviewer) => update({ reviewer })}
                />
              </>
            )}
            <SinglePill label="Created" options={CREATED} value={f.created} onChange={(created) => update({ created })} />
            <SinglePill label="Updated" options={UPDATED} value={f.updated} onChange={(updated) => update({ updated })} />
          </div>

          <div className="list-meta">
            <div className="filter-tokens" aria-label="Active filters">
              <span className="list-count" role="status">
                {tokens.length > 0 ? `${visible.length} of ${items.length}` : `${items.length}`} {meta.noun}
              </span>
              {tokens}
              {tokens.length > 0 && (
                <button type="button" className="btn-link" onClick={() => update({ ...EMPTY, state: f.state, group: f.group, sort: f.sort })}>
                  Clear all
                </button>
              )}
            </div>
            <div className="list-meta-tools">
              <SinglePill label="Group" options={GROUPS[page]} value={f.group} onChange={(group) => update({ group })} showWhenDefault />
              <SinglePill label="Sort" options={SORTS} value={f.sort} onChange={(sort) => update({ sort })} showWhenDefault />
            </div>
          </div>

          {load.loading ? (
            <Loading label={`Loading ${meta.noun}`} />
          ) : neverSynced ? (
            <div className="empty">
              <h2>Reading {meta.noun} from GitHub</h2>
              <p className="muted">The first read of each repository takes a minute. This page fills in as it goes.</p>
            </div>
          ) : visible.length === 0 ? (
            <div className="empty-inline tracker-none">
              <p>No {meta.noun} match.</p>
              {narrowed && (
                <button type="button" className="btn btn-small" onClick={() => update({ ...EMPTY, state: f.state })}>
                  Clear filters
                </button>
              )}
            </div>
          ) : (
            <div className="table-wrap list-wrap">
              <table className="list-table tracker-table">
                <thead className="visually-hidden">
                  <tr>
                    <th scope="col">Status</th>
                    <th scope="col">{page === "pulls" ? "Pull request" : "Issue"}</th>
                    <th scope="col">Labels</th>
                    <th scope="col">People</th>
                    <th scope="col">Activity</th>
                  </tr>
                </thead>
                {(() => {
                  let index = 0;
                  return groups.map((g) => {
                    const folded = collapsed.has(g.key);
                    return (
                      <tbody key={g.key || "_"}>
                        {f.group && (
                          <tr className="tracker-group">
                            <th colSpan={5} scope="rowgroup">
                              <button
                                type="button"
                                aria-expanded={!folded}
                                onClick={() =>
                                  setCollapsed((c) => {
                                    const n = new Set(c);
                                    if (n.has(g.key)) n.delete(g.key);
                                    else n.add(g.key);
                                    return n;
                                  })
                                }
                              >
                                <svg className="group-chevron" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
                                  <path d="M6 4l4 4-4 4" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
                                </svg>
                                <GroupLabel by={f.group} label={g.label} groupKey={g.key} color={labelColors.get(g.key)} />
                                <span className="group-count">{g.items.length}</span>
                              </button>
                            </th>
                          </tr>
                        )}
                        {!folded &&
                          g.items.map((it) => {
                            const i = index++;
                            return (
                              <ItemRow
                                key={`${g.key}:${it.id}`}
                                it={it}
                                page={page}
                                me={me}
                                index={i}
                                selected={i === selected}
                                showRepo={f.group !== "repo"}
                                onLabel={(name) => !f.label.includes(name) && update({ label: [...f.label, name] })}
                                onRepo={(name) => update({ repo: [name] })}
                              />
                            );
                          })}
                      </tbody>
                    );
                  });
                })()}
              </table>
              <p className="tracker-keys muted" aria-hidden="true">
                <kbd>/</kbd> search · <kbd>j</kbd> <kbd>k</kbd> move · <kbd>o</kbd> open on GitHub
              </p>
            </div>
          )}
        </section>
      )}
    </>
  );
}

/** A view's query, keeping the grouping and order already chosen. */
function mergeView(viewQuery: string, current: Filters): URLSearchParams {
  const v = parseFilters(new URLSearchParams(viewQuery));
  return new URLSearchParams(filtersQuery({ ...v, state: v.state !== "open" ? v.state : current.state, group: current.group, sort: current.sort }));
}

function ViewCount({ query, items, me, now }: { query: string; items: Item[]; me: Me; now: number }) {
  const f = parseFilters(new URLSearchParams(query));
  const n = items.filter((it) => matches(it, f, me, now)).length;
  return <span className="view-count">{n}</span>;
}

function NameView({ onSave, onCancel }: { onSave: (name: string) => Promise<void>; onCancel: () => void }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) return;
    setBusy(true);
    await onSave(name.trim());
    setBusy(false);
  }
  return (
    <form className="view-name" onSubmit={submit}>
      <input
        autoFocus
        value={name}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => e.key === "Escape" && onCancel()}
        placeholder="Name this view"
        maxLength={60}
        aria-label="Name of the view"
      />
      <button type="submit" className="btn btn-small btn-primary" disabled={busy || !name.trim()}>
        Save
      </button>
      <button type="button" className="btn btn-small" onClick={onCancel}>
        Cancel
      </button>
    </form>
  );
}

function PinIcon({ filled }: { filled?: boolean }) {
  return (
    <svg className="pin-icon" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false">
      <path
        d="M9.8 1.8 14.2 6.2 12.4 6.9 10.2 9.1 10.4 12.2 9.4 13.2 6.6 10.4 3 14 2 13 5.6 9.4 2.8 6.6 3.8 5.6 6.9 5.8 9.1 3.6Z"
        fill={filled ? "currentColor" : "none"}
        stroke="currentColor"
        strokeWidth="1.2"
        strokeLinejoin="round"
      />
    </svg>
  );
}

/** Each active filter as a token that removes itself. */
function activeTokens(f: Filters, page: TrackerPage, update: (c: Partial<Filters>) => void): ReactNode[] {
  const out: ReactNode[] = [];
  const name = (v: string) => (v === ME ? "me" : v === NOBODY ? "nobody" : v);
  const list = (key: keyof Filters & ("repo" | "label" | "nolabel" | "author" | "assignee" | "review" | "requested" | "reviewer"), label: string) => {
    for (const v of f[key]) {
      out.push(
        <Token
          key={`${key}:${v}`}
          name={label}
          value={key === "review" ? REVIEW_LABELS[v] ?? v : name(v)}
          onRemove={() => update({ [key]: f[key].filter((x) => x !== v) })}
        />,
      );
    }
  };
  if (f.q) out.push(<Token key="q" name="search" value={f.q} onRemove={() => update({ q: "" })} />);
  list("repo", "repo");
  list("label", "label");
  list("nolabel", "not label");
  if (f.untriaged) out.push(<Token key="untriaged" name="untriaged" value="yes" onRemove={() => update({ untriaged: false })} />);
  list("author", "author");
  list("assignee", "assignee");
  if (page === "pulls") {
    if (f.waiting) out.push(<Token key="waiting" name="waiting on" value="me" onRemove={() => update({ waiting: false })} />);
    list("review", "review");
    list("requested", "requested");
    list("reviewer", "reviewed by");
  }
  if (f.created) out.push(<Token key="created" name="created" value={CREATED.find((c) => c.value === f.created)?.label ?? f.created} onRemove={() => update({ created: "" })} />);
  if (f.updated) out.push(<Token key="updated" name="updated" value={UPDATED.find((c) => c.value === f.updated)?.label ?? f.updated} onRemove={() => update({ updated: "" })} />);
  return out;
}

function Token({ name, value, onRemove }: { name: string; value: string; onRemove: () => void }) {
  return (
    <span className="token">
      <span className="token-name">{name}</span>
      <span className="token-value">{value}</span>
      <button type="button" aria-label={`Remove ${name} ${value}`} onClick={onRemove}>
        ×
      </button>
    </span>
  );
}

function GroupLabel({ by, label, groupKey, color }: { by: string; label: string; groupKey: string; color?: string }) {
  if ((by === "author" || by === "assignee") && groupKey) {
    return (
      <span className="group-label">
        <img className="avatar" src={avatarURL(label)} alt="" width={20} height={20} loading="lazy" />
        {label}
      </span>
    );
  }
  if (by === "label" && groupKey) {
    return (
      <span className="group-label">
        <Swatch style={labelStyle(color) as CSSProperties} />
        {label}
      </span>
    );
  }
  if (by === "review") {
    return (
      <span className={`group-label badge ${REVIEW_BADGE[groupKey] ?? "badge-struck"}`}>{label}</span>
    );
  }
  return <span className="group-label">{label}</span>;
}

// ---- rows ----

const REVIEW_BADGE: Record<string, string> = {
  draft: "badge-offline",
  blocked: "badge-warn",
  changes_requested: "badge-failed",
  needs_review: "badge-pending",
  approved: "badge-approved",
  ready: "badge-online",
};

/** What a pull request's status says, and the line under it. */
function pullStatus(it: Item, me: Me): { label: string; className: string; detail: string } {
  if (it.state === "ITEM_STATE_MERGED") return { label: "Merged", className: "badge-merged", detail: timeAgo(it.mergedAt, "") };
  if (it.state === "ITEM_STATE_CLOSED") return { label: "Closed", className: "badge-struck", detail: timeAgo(it.closedAt, "") };
  const key = reviewKey(it) || "needs_review";
  const names = labelNames(it);
  const parts: string[] = [];
  if (key === "blocked") parts.push(...names.filter((n) => n.startsWith("do-not-merge/") || n === "needs-rebase"));
  const prow = ["lgtm", "approved"].filter((l) => names.includes(l));
  if (prow.length) parts.push(prow.join(" + "));
  const approvers = (it.reviews ?? []).filter((r) => r.state === "APPROVED").map((r) => r.login);
  const changers = (it.reviews ?? []).filter((r) => r.state === "CHANGES_REQUESTED").map((r) => r.login);
  if (changers.length) parts.push(`changes by ${changers.join(", ")}`);
  else if (approvers.length && !prow.length) parts.push(`by ${approvers.join(", ")}`);
  const asked = [...(it.requestedReviewers ?? []), ...(it.requestedTeams ?? [])];
  if (key === "needs_review" && asked.length) parts.push(`asked ${asked.slice(0, 2).join(", ")}${asked.length > 2 ? ` +${asked.length - 2}` : ""}`);
  if (it.checks === "FAILURE" || it.checks === "ERROR") parts.push("checks failing");
  if (it.mergeable === "CONFLICTING" && key !== "blocked") parts.push("conflicts");
  if (waitsOn(it, me)) parts.unshift("waiting on you");
  return { label: REVIEW_LABELS[key], className: REVIEW_BADGE[key], detail: parts.join(" · ") };
}

function issueStatus(it: Item): { label: string; className: string; detail: string } {
  if (it.state === "ITEM_STATE_CLOSED") {
    const planned = it.stateReason !== "NOT_PLANNED";
    return { label: planned ? "Closed" : "Not planned", className: planned ? "badge-merged" : "badge-struck", detail: timeAgo(it.closedAt, "") };
  }
  const n = (it.assignees ?? []).length;
  return n === 0
    ? { label: "Open", className: "badge-pending", detail: "nobody assigned" }
    : { label: "Open", className: "badge-approved", detail: `assigned to ${it.assignees?.slice(0, 2).join(", ")}${n > 2 ? ` +${n - 2}` : ""}` };
}

const LABELS_SHOWN = 3;

function ItemRow({
  it,
  page,
  me,
  index,
  selected,
  showRepo,
  onLabel,
  onRepo,
}: {
  it: Item;
  page: TrackerPage;
  me: Me;
  index: number;
  selected: boolean;
  showRepo: boolean;
  onLabel: (name: string) => void;
  onRepo: (name: string) => void;
}) {
  const st = page === "pulls" ? pullStatus(it, me) : issueStatus(it);
  const labels = it.labels ?? [];
  const reviewBy = new Map((it.reviews ?? []).map((r) => [(r.login ?? "").toLowerCase(), r.state]));
  // Assignees first, then who is asked to review, then who reviewed.
  const people: string[] = [];
  for (const l of [...(it.assignees ?? []), ...(it.requestedReviewers ?? []), ...(it.reviews ?? []).map((r) => r.login ?? "")]) {
    if (l && !people.some((p) => p.toLowerCase() === l.toLowerCase())) people.push(l);
  }
  const role = (login: string) => {
    const r = reviewBy.get(login.toLowerCase());
    const parts = [];
    if ((it.assignees ?? []).some((a) => a.toLowerCase() === login.toLowerCase())) parts.push("assigned");
    if ((it.requestedReviewers ?? []).some((a) => a.toLowerCase() === login.toLowerCase())) parts.push("asked to review");
    if (r === "APPROVED") parts.push("approved");
    else if (r === "CHANGES_REQUESTED") parts.push("requested changes");
    else if (r === "COMMENTED") parts.push("commented");
    return `${login}: ${parts.join(", ")}`;
  };
  const ring = (login: string) => {
    const r = reviewBy.get(login.toLowerCase());
    return r === "APPROVED" ? " ring-ok" : r === "CHANGES_REQUESTED" ? " ring-danger" : "";
  };

  return (
    <tr className={`tracker-row${selected ? " is-selected" : ""}`} data-row={index}>
      <td className="tracker-status">
        <div className="status-cell">
          <span className={`badge ${st.className}`}>{st.label}</span>
          {st.detail && (
            <span className="status-detail" title={st.detail}>
              {st.detail}
            </span>
          )}
        </div>
      </td>
      <th scope="row" className="tracker-title">
        <div className="cell-stack">
          <a className="cell-title" href={it.htmlUrl} target="_blank" rel="noreferrer">
            {it.title}
          </a>
          <span className="cell-sub">
            {showRepo && (
              <button type="button" className="sub-link" onClick={() => onRepo(it.repository ?? "")} title={`Only ${it.repository}`}>
                {it.repository}
              </button>
            )}
            <span className="mono-num">#{it.number}</span>
            <span title={formatDateTime(it.createdAt)}>
              opened {timeAgo(it.createdAt)} by {it.author || "someone"}
            </span>
            {page === "pulls" && it.baseRef && it.baseRef !== "main" && it.baseRef !== "master" && (
              <span className="chip chip-branch" title="Base branch">
                {it.baseRef}
              </span>
            )}
          </span>
        </div>
      </th>
      <td className="tracker-labels">
        <span className="chips">
          {labels.slice(0, LABELS_SHOWN).map((l) => (
            <button
              key={l.name}
              type="button"
              className="label-chip"
              style={labelStyle(l.color) as CSSProperties}
              onClick={() => onLabel(l.name ?? "")}
              title={`Only ${l.name}`}
            >
              {l.name}
            </button>
          ))}
          {labels.length > LABELS_SHOWN && (
            <span className="chip chip-more" title={labels.slice(LABELS_SHOWN).map((l) => l.name).join(", ")}>
              +{labels.length - LABELS_SHOWN}
            </span>
          )}
        </span>
      </td>
      <td className="tracker-people">
        <span className="avatar-stack">
          {people.slice(0, 4).map((p) => (
            <img
              key={p}
              className={`avatar${ring(p)}`}
              src={avatarURL(p)}
              alt={p}
              title={role(p)}
              width={22}
              height={22}
              loading="lazy"
            />
          ))}
          {people.length > 4 && (
            <span className="avatar avatar-fallback avatar-more" title={people.slice(4).join(", ")}>
              +{people.length - 4}
            </span>
          )}
        </span>
      </td>
      <td className="tracker-activity">
        <div className="activity">
          {page === "pulls" && it.state === "ITEM_STATE_OPEN" && <Checks state={it.checks} />}
          {(it.comments ?? 0) > 0 && (
            <span className="activity-comments" title={`${it.comments} comments`}>
              <svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true">
                <path d="M2.5 3.5h11v7h-6l-3 2.5v-2.5h-2z" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" />
              </svg>
              {it.comments}
            </span>
          )}
          <span className="activity-time" title={`Updated ${formatDateTime(it.updatedAt)}`}>
            {timeAgo(it.updatedAt)}
          </span>
        </div>
        {page === "pulls" && ((it.additions ?? 0) > 0 || (it.deletions ?? 0) > 0) && (
          <div className="diffstat">
            <span className="diff-add">+{it.additions}</span> <span className="diff-del">−{it.deletions}</span>
          </div>
        )}
      </td>
    </tr>
  );
}

function Checks({ state }: { state?: string }) {
  if (!state) return null;
  const s = {
    SUCCESS: ["checks-ok", "Checks pass"],
    FAILURE: ["checks-fail", "Checks fail"],
    ERROR: ["checks-fail", "Checks errored"],
    PENDING: ["checks-pending", "Checks running"],
    EXPECTED: ["checks-pending", "Checks expected"],
  }[state] ?? ["checks-pending", state];
  return <span className={`checks ${s[0]}`} title={s[1]} aria-label={s[1]} />;
}

/** How fresh the copy is, and a way to read it again now. */
function SyncStatus({ org, repos, onSynced }: { org: string; repos: TrackedRepository[]; onSynced: () => Promise<void> }) {
  const [asked, setAsked] = useState<number>();
  const [error, setError] = useState<string>();
  const failing = repos.filter((r) => r.syncError);
  const times = repos.map((r) => parseTime(r.syncedAt)?.getTime()).filter((t): t is number => t !== undefined);
  const oldest = times.length === repos.length && times.length > 0 ? Math.min(...times) : undefined;
  const syncing = asked !== undefined && (oldest === undefined || oldest < asked);

  useEffect(() => {
    if (!syncing) return;
    const timer = window.setInterval(() => void onSynced(), 4000);
    // Give up waiting after two minutes; the next poll shows what happened.
    const stop = window.setTimeout(() => setAsked(undefined), 120_000);
    return () => {
      window.clearInterval(timer);
      window.clearTimeout(stop);
    };
  }, [syncing, onSynced]);

  async function sync() {
    setError(undefined);
    try {
      await api.syncItems(org);
      setAsked(Date.now());
    } catch (err) {
      setError(errorMessage(err));
    }
  }

  return (
    <div className="sync-status">
      {failing.length > 0 && (
        <span
          className="badge badge-warn sync-problem"
          title={failing.map((r) => `${r.fullName}: ${r.syncError}`).join("\n")}
        >
          {failing.length} {failing.length === 1 ? "repository" : "repositories"} not read
        </span>
      )}
      <span className="muted" title={repos.map((r) => `${r.fullName}: ${formatDateTime(r.syncedAt, "not yet")}`).join("\n")}>
        {syncing ? "Reading from GitHub…" : oldest ? `Synced ${timeAgo(new Date(oldest).toISOString())}` : "Not synced yet"}
      </span>
      <button type="button" className="btn btn-small" disabled={syncing} onClick={() => void sync()} title={error}>
        <svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" className={syncing ? "spin" : undefined}>
          <path d="M13 8a5 5 0 1 1-1.5-3.6M13 2.5v2.8h-2.8" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
        Sync
      </button>
    </div>
  );
}
