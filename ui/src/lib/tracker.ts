import type { Item, ReviewState } from "../api";
import { searchMatcher } from "../components/filter";
import { parseTime } from "./time";

/*
 * Filters for the Issues and Pull requests pages. The open items of every
 * tracked repository are loaded at once and filtered here, so every click is
 * answered without a request. What is chosen lives in the URL, so a view can
 * be bookmarked, shared and saved.
 */

export type TrackerPage = "issues" | "pulls";

/** Fired when saved views change: the navigation lists the pinned ones. */
export const VIEWS_CHANGED = "faros:saved-views";

/** Stands for the signed-in person in author, assignee and reviewer filters. */
export const ME = "@me";
/** Stands for "nobody" in the assignee filter. */
export const NOBODY = "none";

export interface Filters {
  q: string;
  /** issues: open, closed. pulls: open, draft, merged, closed. */
  state: string;
  /** owner/name, with * for any run of characters. Any may match. */
  repo: string[];
  /** Labels an item must all have. */
  label: string[];
  /** Labels an item must have none of. */
  nolabel: string[];
  /** No labels, or one that asks for triage. */
  untriaged: boolean;
  author: string[];
  assignee: string[];
  /** Pull requests: review states, any of. */
  review: string[];
  /** Pull requests: someone asked to review, any of. Teams as "team:slug". */
  requested: string[];
  /** Pull requests: someone who left a review, any of. */
  reviewer: string[];
  /** Pull requests: the signed-in person is asked to review, or assigned. */
  waiting: boolean;
  /** "7d": within the last 7 days. */
  created: string;
  /** "7d": within the last 7 days; "-30d": not in the last 30 days. */
  updated: string;
  group: string;
  sort: string;
}

const LIST_KEYS = ["repo", "label", "nolabel", "author", "assignee", "review", "requested", "reviewer"] as const;
type ListKey = (typeof LIST_KEYS)[number];

export function parseFilters(params: URLSearchParams): Filters {
  const list = (k: ListKey) => params.getAll(k).filter(Boolean);
  return {
    q: params.get("q") ?? "",
    state: params.get("state") ?? "open",
    repo: list("repo"),
    label: list("label"),
    nolabel: list("nolabel"),
    untriaged: params.get("untriaged") === "1",
    author: list("author"),
    assignee: list("assignee"),
    review: list("review"),
    requested: list("requested"),
    reviewer: list("reviewer"),
    waiting: params.get("waiting") === "1",
    created: params.get("created") ?? "",
    updated: params.get("updated") ?? "",
    group: params.get("group") ?? "",
    sort: params.get("sort") ?? "",
  };
}

/** The URL query for filters, in a fixed order, leaving out what is at its default. */
export function filtersQuery(f: Filters): string {
  const p = new URLSearchParams();
  if (f.q) p.set("q", f.q);
  if (f.state && f.state !== "open") p.set("state", f.state);
  for (const k of LIST_KEYS) for (const v of f[k]) p.append(k, v);
  if (f.untriaged) p.set("untriaged", "1");
  if (f.waiting) p.set("waiting", "1");
  if (f.created) p.set("created", f.created);
  if (f.updated) p.set("updated", f.updated);
  if (f.group) p.set("group", f.group);
  if (f.sort) p.set("sort", f.sort);
  return p.toString();
}

/** The part of a query that narrows the items, without grouping and order. */
export function narrowingQuery(f: Filters): string {
  return filtersQuery({ ...f, group: "", sort: "" });
}

export const EMPTY: Filters = parseFilters(new URLSearchParams());

// ---- matching ----

/** Lower-cased logins that stand for the signed-in person. */
export type Me = Set<string>;

const lower = (s: string | undefined) => (s ?? "").toLowerCase();

/** Whether a login is one of the wanted ones, where "@me" stands for the signed-in person. */
function isOneOf(login: string | undefined, wanted: string[], me: Me): boolean {
  const l = lower(login);
  if (!l) return false;
  return wanted.some((w) => (w === ME ? me.has(l) : lower(w) === l));
}

function anyOneOf(logins: string[] | undefined, wanted: string[], me: Me): boolean {
  return (logins ?? []).some((l) => isOneOf(l, wanted, me));
}

function globMatcher(pattern: string): (s: string) => boolean {
  if (!pattern.includes("*")) return (s) => lower(s) === lower(pattern);
  const re = new RegExp(
    "^" +
      pattern
        .split("*")
        .map((part) => part.replace(/[.+?^${}()|[\]\\]/g, "\\$&"))
        .join(".*") +
      "$",
    "i",
  );
  return (s) => re.test(s);
}

const DAY = 24 * 3600 * 1000;

/** Whether a time falls in a window: "7d" is within 7 days, "-30d" is longer ago than 30. */
function inWindow(value: string | undefined, window: string, now: number): boolean {
  const m = /^(-?)(\d+)d$/.exec(window);
  if (!m) return true;
  const t = parseTime(value)?.getTime();
  if (t === undefined) return false;
  const edge = now - Number(m[2]) * DAY;
  return m[1] === "-" ? t < edge : t >= edge;
}

export function labelNames(it: Item): string[] {
  return (it.labels ?? []).map((l) => l.name ?? "").filter(Boolean);
}

const TRIAGE = /(^|\/)needs-triage$|^triage\/needs/;

export function isUntriaged(it: Item): boolean {
  const names = labelNames(it);
  return names.length === 0 || names.some((n) => TRIAGE.test(n));
}

/** The latest review state of one person on a pull request, if any. */
export function reviewOf(it: Item, me: Me): string | undefined {
  return (it.reviews ?? []).find((r) => me.has(lower(r.login)))?.state;
}

/**
 * Whether an open pull request waits on the signed-in person: they are asked
 * to review it, or assigned to it, which is how Prow asks; unless they wrote
 * it or already approved it.
 */
export function waitsOn(it: Item, me: Me): boolean {
  if (it.state !== "ITEM_STATE_OPEN" || it.draft || it.reviewState === "REVIEW_STATE_DRAFT") return false;
  if (me.has(lower(it.author))) return false;
  if (reviewOf(it, me) === "APPROVED") return false;
  return (it.requestedReviewers ?? []).some((l) => me.has(lower(l))) || (it.assignees ?? []).some((l) => me.has(lower(l)));
}

/** A facet: the part of the filters it narrows by is left out when its own choices are counted. */
export type FacetKey = ListKey | "state";

/**
 * Whether an item passes the filters. `except` leaves one facet out, so a
 * dropdown can count what choosing each of its values would give.
 */
export function matches(it: Item, f: Filters, me: Me, now: number, except?: FacetKey): boolean {
  if (except !== "state" && f.state === "draft" && !(it.draft || it.reviewState === "REVIEW_STATE_DRAFT")) return false;
  if (except !== "repo" && f.repo.length > 0 && !f.repo.some((r) => globMatcher(r)(it.repository ?? ""))) return false;
  const names = labelNames(it);
  if (except !== "label" && !f.label.every((l) => names.includes(l))) return false;
  if (except !== "nolabel" && f.nolabel.some((l) => names.includes(l))) return false;
  if (f.untriaged && !isUntriaged(it)) return false;
  if (except !== "author" && f.author.length > 0 && !isOneOf(it.author, f.author, me)) return false;
  if (except !== "assignee" && f.assignee.length > 0) {
    const nobody = f.assignee.includes(NOBODY) && (it.assignees ?? []).length === 0;
    if (!nobody && !anyOneOf(it.assignees, f.assignee, me)) return false;
  }
  if (except !== "review" && f.review.length > 0 && !f.review.includes(reviewKey(it))) return false;
  if (except !== "requested" && f.requested.length > 0) {
    const teams = (it.requestedTeams ?? []).map((t) => `team:${t}`);
    if (!anyOneOf(it.requestedReviewers, f.requested, me) && !teams.some((t) => f.requested.includes(t))) return false;
  }
  if (except !== "reviewer" && f.reviewer.length > 0 && !anyOneOf((it.reviews ?? []).map((r) => r.login ?? ""), f.reviewer, me)) {
    return false;
  }
  if (f.waiting && !waitsOn(it, me)) return false;
  if (f.created && !inWindow(it.createdAt, f.created, now)) return false;
  if (f.updated && !inWindow(it.updatedAt, f.updated, now)) return false;
  if (f.q) {
    const text = [it.title, it.repository, `#${it.number}`, it.author, ...names, ...(it.assignees ?? []), it.milestone, it.headRef];
    if (!searchMatcher(f.q)(text)) return false;
  }
  return true;
}

/** Counts how many items would match for each value of a facet. */
export function facetCounts(
  items: Item[],
  f: Filters,
  me: Me,
  now: number,
  key: FacetKey,
  valuesOf: (it: Item) => string[],
): Map<string, number> {
  const counts = new Map<string, number>();
  for (const it of items) {
    if (!matches(it, f, me, now, key)) continue;
    for (const v of new Set(valuesOf(it))) counts.set(v, (counts.get(v) ?? 0) + 1);
  }
  return counts;
}

// ---- review states ----

/** Review states in the order they are worked through: what blocks first, what is done last. */
export const REVIEW_ORDER = ["changes_requested", "needs_review", "approved", "ready", "blocked", "draft"] as const;

const REVIEW_KEYS: Record<string, string> = {
  REVIEW_STATE_DRAFT: "draft",
  REVIEW_STATE_BLOCKED: "blocked",
  REVIEW_STATE_CHANGES_REQUESTED: "changes_requested",
  REVIEW_STATE_NEEDS_REVIEW: "needs_review",
  REVIEW_STATE_APPROVED: "approved",
  REVIEW_STATE_READY: "ready",
};

/** The short form of a pull request's review state, as filters and URLs use it. */
export function reviewKey(it: Item): string {
  return REVIEW_KEYS[it.reviewState as ReviewState] ?? "";
}

export const REVIEW_LABELS: Record<string, string> = {
  draft: "Draft",
  blocked: "Blocked",
  changes_requested: "Changes requested",
  needs_review: "Needs review",
  approved: "Approved",
  ready: "Ready to merge",
};

// ---- views ----

export interface View {
  id: string;
  name: string;
  query: string;
}

/** Views every organization starts with. */
export const BUILT_IN_VIEWS: Record<TrackerPage, View[]> = {
  issues: [
    { id: "new", name: "New this week", query: "created=7d&assignee=none" },
    { id: "untriaged", name: "Untriaged", query: "untriaged=1" },
    { id: "assigned", name: "Assigned to me", query: "assignee=%40me" },
    { id: "mine", name: "Opened by me", query: "author=%40me" },
    { id: "stale", name: "Stale", query: "updated=-30d" },
  ],
  pulls: [
    { id: "waiting", name: "Waiting on me", query: "waiting=1" },
    { id: "needs-review", name: "Needs review", query: "review=needs_review&review=changes_requested" },
    { id: "approved", name: "Approved", query: "review=approved&review=ready" },
    { id: "blocked", name: "Blocked", query: "review=blocked" },
    { id: "mine", name: "Mine", query: "author=%40me" },
  ],
};

/** Whether the filters are exactly what a view sets, ignoring grouping and order. */
export function isView(f: Filters, viewQuery: string): boolean {
  return narrowingQuery(f) === narrowingQuery(parseFilters(new URLSearchParams(viewQuery)));
}

// ---- grouping and order ----

export interface Group {
  key: string;
  label: string;
  items: Item[];
}

export const GROUPS: Record<TrackerPage, { value: string; label: string }[]> = {
  issues: [
    { value: "", label: "None" },
    { value: "repo", label: "Repository" },
    { value: "assignee", label: "Assignee" },
    { value: "author", label: "Author" },
    { value: "label", label: "Label" },
  ],
  pulls: [
    { value: "", label: "None" },
    { value: "repo", label: "Repository" },
    { value: "review", label: "Review state" },
    { value: "assignee", label: "Assignee" },
    { value: "author", label: "Author" },
    { value: "label", label: "Label" },
  ],
};

export const SORTS = [
  { value: "", label: "Recently updated" },
  { value: "created", label: "Newest" },
  { value: "oldest", label: "Oldest" },
  { value: "comments", label: "Most discussed" },
];

const time = (v: string | undefined) => parseTime(v)?.getTime() ?? 0;

export function sortItems(items: Item[], sort: string): Item[] {
  const out = [...items];
  switch (sort) {
    case "created":
      return out.sort((a, b) => time(b.createdAt) - time(a.createdAt));
    case "oldest":
      return out.sort((a, b) => time(a.createdAt) - time(b.createdAt));
    case "comments":
      return out.sort((a, b) => (b.comments ?? 0) - (a.comments ?? 0) || time(b.updatedAt) - time(a.updatedAt));
  }
  return out.sort((a, b) => time(b.updatedAt) - time(a.updatedAt));
}

/**
 * Splits items into groups. An item with several assignees or labels is in
 * each of their groups.
 */
export function groupItems(items: Item[], by: string): Group[] {
  if (!by) return [{ key: "", label: "", items }];
  const groups = new Map<string, Group>();
  const add = (key: string, label: string, it: Item) => {
    let g = groups.get(key);
    if (!g) groups.set(key, (g = { key, label, items: [] }));
    g.items.push(it);
  };
  for (const it of items) {
    switch (by) {
      case "repo":
        add(it.repository ?? "", it.repository ?? "", it);
        break;
      case "review": {
        const k = reviewKey(it) || "other";
        add(k, REVIEW_LABELS[k] ?? "Closed", it);
        break;
      }
      case "author":
        add(lower(it.author), it.author || "Unknown", it);
        break;
      case "assignee":
        if ((it.assignees ?? []).length === 0) add("", "Unassigned", it);
        for (const a of it.assignees ?? []) add(lower(a), a, it);
        break;
      case "label": {
        const names = labelNames(it);
        if (names.length === 0) add("", "No labels", it);
        for (const n of names) add(n, n, it);
        break;
      }
    }
  }
  const out = [...groups.values()];
  if (by === "review") {
    const rank = (k: string) => {
      const i = (REVIEW_ORDER as readonly string[]).indexOf(k);
      return i < 0 ? REVIEW_ORDER.length : i;
    };
    return out.sort((a, b) => rank(a.key) - rank(b.key));
  }
  if (by === "repo") return out.sort((a, b) => a.label.localeCompare(b.label));
  // The empty group ("Unassigned", "No labels") goes last; the rest by size.
  return out.sort((a, b) => Number(a.key === "") - Number(b.key === "") || b.items.length - a.items.length || a.label.localeCompare(b.label));
}

/** The GitHub avatar of a login. */
export function avatarURL(login: string): string {
  return `https://github.com/${encodeURIComponent(login)}.png?size=48`;
}

/** Turns a GitHub label colour into one that reads on this theme. */
export function labelStyle(color: string | undefined): Record<string, string> {
  const hex = /^[0-9a-f]{6}$/i.test(color ?? "") ? `#${color}` : "var(--muted)";
  return { "--label": hex };
}
