import { useEffect, useState } from "react";
import type { Run, RunStatus, RunTrigger } from "../api";
import { parseTime } from "./time";

const STATUS: Record<string, { label: string; className: string }> = {
  STATUS_QUEUED: { label: "Queued", className: "badge-offline" },
  STATUS_RUNNING: { label: "Running", className: "badge-running" },
  STATUS_SUCCEEDED: { label: "Succeeded", className: "badge-online" },
  STATUS_FAILED: { label: "Failed", className: "badge-failed" },
  STATUS_CANCELLED: { label: "Cancelled", className: "badge-struck" },
  STATUS_SUPERSEDED: { label: "Superseded", className: "badge-struck" },
};

/** The statuses a list of runs can be narrowed to. */
export const RUN_STATUSES = Object.entries(STATUS).map(([value, s]) => ({ value, label: s.label }));

export function RunStatusBadge({ status }: { status: RunStatus | undefined }) {
  const s = (status && STATUS[status]) || { label: "Unknown", className: "badge-struck" };
  return <span className={`badge ${s.className}`}>{s.label}</span>;
}

const SHORT_DETAIL = 90;

/**
 * Why a run is waiting or failed, short enough for a row of a table: its first
 * line, cut where it gets long. The run's own page shows all of it.
 */
export function shortDetail(detail: string): string {
  const line = detail.split("\n", 1)[0].trim();
  return line.length > SHORT_DETAIL ? `${line.slice(0, SHORT_DETAIL).trimEnd()}…` : line;
}

/** A run that can still change: it is waiting for a runner or being reviewed. */
export function isActive(status: RunStatus | undefined): boolean {
  return status === "STATUS_QUEUED" || status === "STATUS_RUNNING";
}

const TRIGGER: Record<string, string> = {
  TRIGGER_WEBHOOK: "Pull request",
  TRIGGER_MANUAL: "Manual",
  TRIGGER_RETRY: "Rerun",
  TRIGGER_COMMENT: "Comment",
  TRIGGER_SCHEDULE: "Schedule",
  TRIGGER_LABEL: "Label",
};

/** What a digest's event kinds are called. */
export const DIGEST_KIND_LABEL: Record<string, string> = {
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

/** A run that writes a digest's message: no repository, no findings, a message in place of the summary. */
export function isDigest(run: Run): boolean {
  return run.kind === "KIND_DIGEST";
}

/**
 * A run that answers instead of reviewing: a follow-up to something said to the
 * reviewer, or an iteration on a pull request it opened. It has a reply, not findings.
 */
export function isFollowUp(run: Run): boolean {
  return run.kind === "KIND_FOLLOW_UP" || run.kind === "KIND_ITERATION";
}

const KIND: Record<string, string> = {
  KIND_FOLLOW_UP: "Follow-up",
  KIND_ITERATION: "Iteration on its own pull request",
  KIND_DIGEST: "Digest",
};

/** The kinds a list of runs can be narrowed to. */
export const RUN_KINDS = [
  { value: "KIND_REVIEW", label: "Review" },
  { value: "KIND_FOLLOW_UP", label: "Follow-up" },
  { value: "KIND_ITERATION", label: "Iteration" },
  { value: "KIND_DIGEST", label: "Digest" },
];

export function kindLabel(run: Run): string {
  return (run.kind && KIND[run.kind]) || "Review";
}

/** What started the run. */
export function triggerLabel(run: Run): string {
  if (run.kind === "KIND_FOLLOW_UP") return "Comment";
  if (run.kind === "KIND_ITERATION") return run.trigger === "TRIGGER_COMMENT" ? "Comment" : "Checks or review";
  const trigger: RunTrigger | undefined = run.trigger;
  return (trigger && TRIGGER[trigger]) || "—";
}

export function shortSha(sha: string | undefined): string {
  return sha ? sha.slice(0, 7) : "";
}

/** The current time, refreshed every second while `active`, so running durations tick. */
export function useNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [active]);
  return now;
}

/** How long the review took, or has been taking so far. Empty before it starts. */
export function runDuration(run: Run, now: number): string {
  const start = parseTime(run.startedAt);
  if (!start) return "";
  const end = parseTime(run.finishedAt)?.getTime() ?? (run.status === "STATUS_RUNNING" ? now : undefined);
  if (end === undefined) return "";
  const seconds = Math.max(0, Math.round((end - start.getTime()) / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${String(seconds % 60).padStart(2, "0")}s`;
  return `${Math.floor(minutes / 60)}h ${String(minutes % 60).padStart(2, "0")}m`;
}
