import { useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from "react";

/*
 * Filter pills: a button that names a filter and what is chosen in it, and a
 * popover to choose with. A popover closes on Escape and on a click outside.
 */

function usePopover() {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey, true);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey, true);
    };
  }, [open]);
  return { open, setOpen, ref };
}

function Chevron() {
  return (
    <svg className="pill-chevron" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false">
      <path d="M4 6l4 4 4-4" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export interface PillOption {
  value: string;
  label?: string;
  count?: number;
  /** Shown before the label: a colour swatch, an avatar. */
  lead?: ReactNode;
  /** Kept at the top, above the search: "Me", "Nobody". */
  pinned?: boolean;
}

/** How many options a popover lists before it asks for a search. */
const SHOWN = 60;

/**
 * A filter of several values. With `onExclude`, each value can also be
 * excluded: the minus beside it, or Alt-click.
 */
export function MultiPill({
  label,
  options,
  selected,
  excluded = [],
  onChange,
  onExclude,
  searchPlaceholder,
  empty = "Nothing to choose from",
}: {
  label: string;
  options: PillOption[];
  selected: string[];
  excluded?: string[];
  onChange: (selected: string[]) => void;
  onExclude?: (excluded: string[]) => void;
  searchPlaceholder?: string;
  empty?: string;
}) {
  const { open, setOpen, ref } = usePopover();
  const [query, setQuery] = useState("");
  const listId = useId();
  const nameOf = (v: string) => options.find((o) => o.value === v)?.label ?? v;
  const active = selected.length + excluded.length > 0;

  const q = query.trim().toLowerCase();
  const pinned = options.filter((o) => o.pinned);
  const rest = options
    .filter((o) => !o.pinned && (!q || (o.label ?? o.value).toLowerCase().includes(q)))
    // Chosen ones first, then by how many items each would give.
    .sort(
      (a, b) =>
        Number(selected.includes(b.value) || excluded.includes(b.value)) -
          Number(selected.includes(a.value) || excluded.includes(a.value)) ||
        (b.count ?? 0) - (a.count ?? 0) ||
        (a.label ?? a.value).localeCompare(b.label ?? b.value),
    );

  function toggle(v: string, exclude: boolean) {
    if (exclude && onExclude) {
      onChange(selected.filter((s) => s !== v));
      onExclude(excluded.includes(v) ? excluded.filter((s) => s !== v) : [...excluded, v]);
      return;
    }
    if (onExclude && excluded.includes(v)) onExclude(excluded.filter((s) => s !== v));
    onChange(selected.includes(v) ? selected.filter((s) => s !== v) : [...selected, v]);
  }

  let summary: ReactNode = label;
  if (active) {
    const first = selected[0] !== undefined ? nameOf(selected[0]) : `not ${nameOf(excluded[0])}`;
    const more = selected.length + excluded.length - 1;
    summary = (
      <>
        {label}: <span className="pill-value">{first}</span>
        {more > 0 && <span className="pill-more">+{more}</span>}
      </>
    );
  }

  const row = (o: PillOption) => {
    const inc = selected.includes(o.value);
    const exc = excluded.includes(o.value);
    return (
      <li key={o.value} className={`pill-option${inc ? " is-on" : ""}${exc ? " is-excluded" : ""}`}>
        <button
          type="button"
          role="menuitemcheckbox"
          aria-checked={inc}
          onClick={(e) => toggle(o.value, e.altKey)}
        >
          <span className="pill-check" aria-hidden="true" />
          {o.lead}
          <span className="pill-option-label">{o.label ?? o.value}</span>
          {o.count !== undefined && <span className="pill-count">{o.count}</span>}
        </button>
        {onExclude && (
          <button
            type="button"
            className="pill-exclude"
            aria-pressed={exc}
            aria-label={`${exc ? "Stop excluding" : "Exclude"} ${o.label ?? o.value}`}
            title={exc ? "Excluded" : "Exclude"}
            onClick={() => toggle(o.value, true)}
          >
            −
          </button>
        )}
      </li>
    );
  };

  return (
    <div className="pill-wrap" ref={ref}>
      <button
        type="button"
        className={`pill${active ? " is-active" : ""}`}
        aria-haspopup="true"
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        onClick={() => setOpen(!open)}
      >
        {summary}
        <Chevron />
      </button>
      {open && (
        <div className="pill-pop" id={listId}>
          {options.length > 8 && (
            <input
              type="search"
              className="pill-search"
              autoFocus
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={searchPlaceholder ?? `Find ${label.toLowerCase()}`}
              aria-label={`Find ${label.toLowerCase()}`}
              spellCheck={false}
            />
          )}
          <ul className="pill-list" role="menu" aria-label={label}>
            {pinned.map(row)}
            {pinned.length > 0 && rest.length > 0 && <li className="pill-sep" role="separator" />}
            {rest.slice(0, SHOWN).map(row)}
            {options.length === 0 && <li className="pill-empty">{empty}</li>}
            {options.length > 0 && rest.length === 0 && pinned.length === 0 && <li className="pill-empty">No match</li>}
            {rest.length > SHOWN && <li className="pill-empty">{rest.length - SHOWN} more: narrow the search</li>}
          </ul>
          {(active || onExclude) && (
            <div className="pill-foot">
              {onExclude && <span className="pill-hint">− or Alt-click excludes</span>}
              {active && (
                <button
                  type="button"
                  className="btn-link"
                  onClick={() => {
                    onChange([]);
                    onExclude?.([]);
                  }}
                >
                  Clear
                </button>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/** A filter of one value, or a choice such as how to group. */
export function SinglePill({
  label,
  options,
  value,
  onChange,
  showWhenDefault = false,
}: {
  label: string;
  options: { value: string; label: string }[];
  value: string;
  onChange: (value: string) => void;
  /** Name the default choice on the button, as "Group: None" does. */
  showWhenDefault?: boolean;
}) {
  const { open, setOpen, ref } = usePopover();
  const current = options.find((o) => o.value === value);
  const active = value !== "" && value !== options[0]?.value;
  return (
    <div className="pill-wrap" ref={ref}>
      <button
        type="button"
        className={`pill${active && !showWhenDefault ? " is-active" : ""}`}
        aria-haspopup="true"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        {active || showWhenDefault ? (
          <>
            {label}: <span className="pill-value">{current?.label ?? value}</span>
          </>
        ) : (
          label
        )}
        <Chevron />
      </button>
      {open && (
        <div className="pill-pop pill-pop-narrow">
          <ul className="pill-list" role="menu" aria-label={label}>
            {options.map((o) => (
              <li key={o.value} className={`pill-option${o.value === value ? " is-on" : ""}`}>
                <button
                  type="button"
                  role="menuitemradio"
                  aria-checked={o.value === value}
                  onClick={() => {
                    onChange(o.value);
                    setOpen(false);
                  }}
                >
                  <span className="pill-radio" aria-hidden="true" />
                  <span className="pill-option-label">{o.label}</span>
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

/** The colour swatch of a label. */
export function Swatch({ style }: { style: CSSProperties }) {
  return <span className="swatch" style={style} aria-hidden="true" />;
}
