import { useState } from "react";
import type { Repository } from "../api";
import { resolvePullRequest } from "../lib/github";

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
