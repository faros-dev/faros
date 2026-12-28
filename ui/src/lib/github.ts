/**
 * Reading what people paste for a repository, pull request or issue: a link
 * copied from GitHub (or a GitHub Enterprise host), owner/name, owner/name#42,
 * or just 42.
 */

import type { Repository } from "../api";

export type ItemRef = {
  /** owner/name, as written. Unset when only a number was given. */
  repository?: string;
  /** The link's origin, e.g. https://github.com. Set only for a link. */
  origin?: string;
  number?: number;
  /** What the link points at. Unset for anything but a link. */
  kind?: "pull" | "issue";
};

const NAME = /^[A-Za-z0-9_.-]+$/;
const SCHEME = /^[a-z][a-z0-9+.-]*:\/\//i;
// host.tld/owner/name without a scheme. A host has a dot; an owner never does.
const BARE_LINK = /^[^/\s]+\.[^/\s]+\/[^/\s]+\/[^/\s]+/;

// First path segments of GitHub pages that are not repositories: /orgs/acme/people.
const RESERVED = new Set([
  "about", "apps", "codespaces", "collections", "dashboard", "enterprises", "explore", "features", "issues",
  "login", "marketplace", "new", "notifications", "organizations", "orgs", "pulls", "search", "settings",
  "sponsors", "topics", "users",
]);

function isLink(s: string): boolean {
  return SCHEME.test(s) || BARE_LINK.test(s);
}

function cleanName(owner: string, name: string): string | undefined {
  const repo = name.replace(/\.git$/i, "");
  if (!NAME.test(owner) || !NAME.test(repo)) return undefined;
  return `${owner}/${repo}`;
}

function positive(s: string): number | undefined {
  if (!/^\d+$/.test(s)) return undefined;
  const n = Number(s);
  return Number.isSafeInteger(n) && n > 0 ? n : undefined;
}

/**
 * Parses a repository, pull request or issue reference. Returns undefined when
 * the text is none of them.
 */
export function parseItemRef(text: string): ItemRef | undefined {
  const s = text.trim();
  if (!s) return undefined;

  // A link, with or without its scheme: github.com/owner/name/pull/42/files.
  if (isLink(s)) {
    const withScheme = SCHEME.test(s) ? s : `https://${s}`;
    let url: URL;
    try {
      url = new URL(withScheme);
    } catch {
      return undefined;
    }
    const parts = url.pathname.split("/").filter(Boolean);
    if (parts.length < 2 || RESERVED.has(parts[0].toLowerCase())) return undefined;
    const repository = cleanName(parts[0], parts[1]);
    if (!repository) return undefined;
    const ref: ItemRef = { repository, origin: url.origin };
    if (parts.length >= 4) {
      const kind = parts[2] === "pull" || parts[2] === "pulls" ? "pull" : parts[2] === "issues" ? "issue" : undefined;
      const number = positive(parts[3]);
      if (kind && number) {
        ref.kind = kind;
        ref.number = number;
      }
    }
    return ref;
  }

  // owner/name, owner/name#42, #42, 42.
  const m = /^(?:([^/\s#]+)\/([^/\s#]+))?\s*(?:#?\s*(\d+))?$/.exec(s);
  if (!m || (!m[1] && !m[3])) return undefined;
  const ref: ItemRef = {};
  if (m[1]) {
    const repository = cleanName(m[1], m[2]);
    if (!repository) return undefined;
    ref.repository = repository;
  }
  if (m[3]) {
    const number = positive(m[3]);
    if (!number) return undefined;
    ref.number = number;
  }
  return ref;
}

/** owner/name from a repository reference or link, or undefined. */
export function parseRepositoryName(text: string): string | undefined {
  return parseItemRef(text)?.repository;
}

/**
 * The first word of a line turned into owner/name when it is a link, the rest of
 * the line kept: "https://github.com/a/b: new prs" becomes "a/b: new prs".
 * Lines that are not links, such as patterns like acme/*, are returned as they are.
 */
export function normalizeRepositoryLine(line: string): string {
  const m = /^(\s*)(\S+)(.*)$/.exec(line);
  if (!m) return line;
  const [, lead, token, rest] = m;
  if (!isLink(token)) return line;
  // Options may follow the link with no space: <link>:new prs. The colon that
  // starts them comes after the path begins, so it is not the scheme's or a port's.
  const scheme = SCHEME.exec(token)?.[0].length ?? 0;
  const path = token.indexOf("/", scheme);
  const colon = path < 0 ? -1 : token.indexOf(":", path);
  const link = colon < 0 ? token : token.slice(0, colon);
  const options = colon < 0 ? "" : token.slice(colon);
  const name = parseRepositoryName(link);
  if (!name) return line;
  return `${lead}${name}${options}${rest}`;
}

/** normalizeRepositoryLine over every line of a text area. */
export function normalizeRepositoryLines(text: string): string {
  return text.split("\n").map(normalizeRepositoryLine).join("\n");
}

export type PullRequestTarget = { repositoryId: string; fullName: string; number: number };

type Resolution = { target?: PullRequestTarget; problem?: string };

/**
 * Finds the pull request a pasted reference points at among the org's repositories.
 * eligible says why a repository found cannot be used, or returns undefined when it can.
 */
export function resolvePullRequest(
  text: string,
  repositories: Repository[],
  eligible: (r: Repository) => string | undefined = () => undefined,
): Resolution {
  if (!text.trim()) return {};
  const ref = parseItemRef(text);
  if (!ref) return { problem: "Paste a pull request link, or write owner/name#42." };
  if (ref.kind === "issue") return { problem: "That links to an issue. Paste a pull request link." };
  if (!ref.number) return { problem: `Add the pull request number: ${ref.repository ?? "owner/name"}#42.` };

  let repo: Repository | undefined;
  if (ref.repository) {
    const name = ref.repository.toLowerCase();
    const matches = repositories.filter((r) => r.id && (r.fullName ?? "").toLowerCase() === name);
    // A link's host decides: the same owner/name on another host is another repository.
    repo = ref.origin
      ? matches.find((r) => !r.htmlUrl || sameOrigin(r.htmlUrl, ref.origin ?? ""))
      : matches[0];
    if (!repo) return { problem: `${ref.repository} is not one of this organization's repositories. Add it under Repositories.` };
  } else {
    const usable = repositories.filter((r) => r.id && !eligible(r));
    if (usable.length !== 1) return { problem: `Which repository? Write owner/name#${ref.number}, or paste the link.` };
    repo = usable[0];
  }
  const why = eligible(repo);
  if (why) return { problem: why };
  return { target: { repositoryId: repo.id ?? "", fullName: repo.fullName ?? "", number: ref.number } };
}

/** For forms that start or preview a review: the repository must have reviews turned on. */
export function reviewsOff(r: Repository): string | undefined {
  return r.enabled ? undefined : `Reviews are off for ${r.fullName}. Turn them on under Repositories.`;
}

function sameOrigin(a: string, b: string): boolean {
  try {
    return new URL(a).origin.toLowerCase() === new URL(b).origin.toLowerCase();
  } catch {
    return false;
  }
}
