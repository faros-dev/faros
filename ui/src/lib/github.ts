/**
 * Reading what people paste for a repository, pull request or issue: a link
 * copied from GitHub (or a GitHub Enterprise host), owner/name, owner/name#42,
 * or just 42.
 */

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
    if (parts.length < 2) return undefined;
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
  const colon = token.endsWith(":");
  const word = colon ? token.slice(0, -1) : token;
  if (!isLink(word)) return line;
  const name = parseRepositoryName(word);
  if (!name) return line;
  return `${lead}${name}${colon ? ":" : ""}${rest}`;
}

/** normalizeRepositoryLine over every line of a text area. */
export function normalizeRepositoryLines(text: string): string {
  return text.split("\n").map(normalizeRepositoryLine).join("\n");
}
