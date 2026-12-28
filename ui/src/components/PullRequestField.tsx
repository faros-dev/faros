import { useState } from "react";
import type { Repository } from "../api";
import { parseItemRef } from "../lib/github";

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
    // The same owner/name on two hosts: the link's host decides.
    repo =
      (ref.origin && matches.find((r) => r.htmlUrl && sameOrigin(r.htmlUrl, ref.origin ?? ""))) || matches[0];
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

/** The text of a pull request field and what it resolves to. */
export function usePullRequestField(repositories: Repository[], eligible?: (r: Repository) => string | undefined) {
  const [text, setText] = useState("");
  const { target, problem } = resolvePullRequest(text, repositories, eligible);
  return { text, setText, target, problem };
}

/**
 * One text field for a pull request: a GitHub link, owner/name#42, or a number
 * when there is only one repository to choose from.
 */
export function PullRequestField({
  field,
  label = "Pull request",
  autoFocus,
}: {
  field: ReturnType<typeof usePullRequestField>;
  label?: string;
  autoFocus?: boolean;
}) {
  const { text, setText, target, problem } = field;
  return (
    <label className="field">
      <span className="field-label">{label}</span>
      <input
        value={text}
        onChange={(e) => setText(e.target.value)}
        placeholder="https://github.com/owner/name/pull/42 or owner/name#42"
        spellCheck={false}
        autoCapitalize="none"
        autoComplete="off"
        aria-invalid={problem ? true : undefined}
        required
        autoFocus={autoFocus}
      />
      <span className="field-hint" role={problem ? "alert" : undefined}>
        {target ? (
          <>
            {target.fullName} #{target.number}
          </>
        ) : (
          problem ?? "Paste the pull request's link from GitHub."
        )}
      </span>
    </label>
  );
}
