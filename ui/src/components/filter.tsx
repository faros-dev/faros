import type { ReactNode } from "react";
import { useSearchParams } from "react-router-dom";

/** One choice of a facet, such as "Failed" under "Status". */
export interface FacetOption<T> {
  value: string;
  label: string;
  test: (row: T) => boolean;
}

/** A property rows are narrowed by, shown as a dropdown. `key` is its query parameter. */
export interface Facet<T> {
  key: string;
  label: string;
  options: FacetOption<T>[];
}

/** Tables with fewer rows than this show no filter: there is nothing to look for. */
const FILTER_FROM = 6;

const SEARCH_HELP = "Every word has to match. * stands for anything, as in org/*-operator.";

/**
 * Turns what was typed into a test for one row's text. Words are separated by
 * spaces and all have to appear, in any order and any case. A * inside a word
 * matches any run of characters within one field.
 */
export function searchMatcher(query: string): (fields: (string | number | undefined)[]) => boolean {
  const tests = query
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .map((word) => {
      if (!word.includes("*")) return (text: string) => text.includes(word);
      const pattern = new RegExp(
        word
          .split("*")
          .map((part) => part.replace(/[.+?^${}()|[\]\\]/g, "\\$&"))
          .join(".*"),
      );
      return (text: string) => pattern.test(text);
    });
  return (fields) => {
    if (tests.length === 0) return true;
    // Fields are on lines of their own, so a * never reaches from one into the next.
    const text = fields
      .filter((f) => f !== undefined && f !== "")
      .join("\n")
      .toLowerCase();
    return tests.every((test) => test(text));
  };
}

export interface TableFilter<T> {
  /** The rows that match. */
  rows: T[];
  /** Whether anything narrows the rows. */
  active: boolean;
  /** The search box and dropdowns, or nothing for a short table. */
  bar: ReactNode;
  /** What to show in place of the table when no row matches. */
  none: ReactNode;
}

/**
 * Search and dropdown filters for a table. What is chosen lives in the URL, so
 * it survives opening a row and coming back, and a filtered view can be shared.
 */
export function useTableFilter<T>(
  rows: T[],
  options: {
    /** What the rows are, in the plural: "runs". */
    noun: string;
    /** The text of a row that the search looks through. */
    text: (row: T) => (string | number | undefined)[];
    facets?: Facet<T>[];
  },
): TableFilter<T> {
  const [params, setParams] = useSearchParams();
  const facets = options.facets ?? [];
  const query = params.get("q") ?? "";
  const chosen = facets.map((f) => f.options.find((o) => o.value === params.get(f.key)));
  const active = query.trim() !== "" || chosen.some(Boolean);

  const matches = searchMatcher(query);
  const visible = active ? rows.filter((row) => chosen.every((o) => !o || o.test(row)) && matches(options.text(row))) : rows;

  function set(key: string, value: string) {
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (value === "") next.delete(key);
        else next.set(key, value);
        return next;
      },
      { replace: true },
    );
  }

  function clear() {
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.delete("q");
        for (const f of facets) next.delete(f.key);
        return next;
      },
      { replace: true },
    );
  }

  const clearButton = (
    <button type="button" className="btn btn-small" onClick={clear}>
      Clear
    </button>
  );

  const bar = (rows.length >= FILTER_FROM || active) && (
    <div className="filter-bar" role="search" aria-label={`Filter ${options.noun}`}>
      <input
        type="search"
        className="filter-search"
        value={query}
        onChange={(e) => set("q", e.target.value)}
        placeholder="Search"
        aria-label={`Search ${options.noun}`}
        title={SEARCH_HELP}
        spellCheck={false}
      />
      {facets.map((f, i) => {
        // Choices no row has are left out, except the one in force.
        const offered = f.options
          .map((o) => ({ option: o, count: rows.filter(o.test).length }))
          .filter(({ option, count }) => count > 0 || option === chosen[i]);
        if (offered.length < 2 && !chosen[i]) return null;
        return (
          <select key={f.key} aria-label={f.label} value={chosen[i]?.value ?? ""} onChange={(e) => set(f.key, e.target.value)}>
            <option value="">{f.label}: all</option>
            {offered.map(({ option, count }) => (
              <option key={option.value} value={option.value}>
                {option.label} ({count})
              </option>
            ))}
          </select>
        );
      })}
      {active && (
        <>
          <span className="muted" role="status">
            {visible.length} of {rows.length}
          </span>
          {clearButton}
        </>
      )}
    </div>
  );

  const none = <p className="empty-inline">No {options.noun} match.</p>;

  return { rows: visible, active, bar: bar || null, none };
}
