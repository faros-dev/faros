const UNITS: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 365 * 24 * 3600],
  ["month", 30 * 24 * 3600],
  ["day", 24 * 3600],
  ["hour", 3600],
  ["minute", 60],
];

const relative = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
const absolute = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const dateOnly = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });

/** Parses an RFC 3339 timestamp. Unset proto timestamps (missing or year 1) give null. */
export function parseTime(value: string | undefined | null): Date | null {
  if (!value) return null;
  const d = new Date(value);
  if (Number.isNaN(d.getTime()) || d.getUTCFullYear() < 1971) return null;
  return d;
}

export function timeAgo(value: string | undefined | null, fallback = "never"): string {
  const d = parseTime(value);
  if (!d) return fallback;
  const seconds = Math.round((d.getTime() - Date.now()) / 1000);
  const abs = Math.abs(seconds);
  if (abs < 45) return seconds <= 0 ? "just now" : "in a moment";
  for (const [unit, size] of UNITS) {
    if (abs >= size) return relative.format(Math.round(seconds / size), unit);
  }
  return relative.format(Math.round(seconds / 60), "minute");
}

export function formatDateTime(value: string | undefined | null, fallback = "—"): string {
  const d = parseTime(value);
  return d ? absolute.format(d) : fallback;
}

export function formatDate(value: string | undefined | null, fallback = "—"): string {
  const d = parseTime(value);
  return d ? dateOnly.format(d) : fallback;
}
