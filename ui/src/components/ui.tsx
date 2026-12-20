import { useEffect, useRef, useState, type ReactNode } from "react";

export function ErrorBanner({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div className="banner banner-error" role="alert">
      <span>{message}</span>
      {onRetry && (
        <button type="button" className="btn btn-small" onClick={onRetry}>
          Retry
        </button>
      )}
    </div>
  );
}

/**
 * The Faros mark: the lighthouse's lantern alone. A hexagonal housing in the
 * text colour holds a lit lamp, and its beam goes out to the right with a
 * bright core. The lamp and beam are lamplight.
 */
export function FarosMark({ className }: { className?: string }) {
  return (
    // Cropped to the drawing, which is wider than it is tall.
    <svg className={className ?? "brand-mark"} viewBox="2 5.6 22 12.8" aria-hidden="true" focusable="false">
      <polygon className="brand-beam" points="12.6,10.4 23.6,6 23.6,18 12.6,13.6" />
      <polygon className="brand-lamp" points="12.6,11.7 23.6,11.5 23.6,12.5 12.6,12.3" />
      <polygon
        points="7.8,6.6 12.5,9.3 12.5,14.7 7.8,17.4 3.1,14.7 3.1,9.3"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinejoin="round"
      />
      <polygon className="brand-lamp" points="7.8,9.4 10.4,12 7.8,14.6 5.2,12" />
    </svg>
  );
}

export function Loading({ label = "Loading" }: { label?: string }) {
  return (
    <p className="loading" role="status">
      <span className="spinner" aria-hidden="true" />
      {label}…
    </p>
  );
}

export function PageHeader({ title, description, actions }: { title: string; description?: string; actions?: ReactNode }) {
  return (
    <header className="page-header">
      <div>
        <h1>{title}</h1>
        {description && <p className="muted">{description}</p>}
      </div>
      {actions && <div className="page-actions">{actions}</div>}
    </header>
  );
}

/** A value the user needs to copy, with a button that reports whether the copy worked. */
export function CopyBlock({ label, value }: { label: string; value: string }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => () => window.clearTimeout(timer.current), []);

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setState("copied");
    } catch {
      setState("failed");
    }
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState("idle"), 2500);
  }

  return (
    <div className="copy-block">
      <div className="copy-block-head">
        <span className="field-label">{label}</span>
        <button type="button" className="btn btn-small" onClick={copy}>
          {state === "copied" ? "Copied" : state === "failed" ? "Select and copy manually" : "Copy"}
        </button>
      </div>
      <pre tabIndex={0} aria-label={label}>
        <code>{value}</code>
      </pre>
    </div>
  );
}

/** A destructive action that asks for confirmation in place instead of opening a dialog. */
export function ConfirmButton({
  label,
  confirmLabel,
  onConfirm,
  disabled,
}: {
  label: string;
  confirmLabel: string;
  onConfirm: () => Promise<void>;
  disabled?: boolean;
}) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);

  if (!asking) {
    return (
      <button type="button" className="btn btn-small btn-danger-quiet" disabled={disabled} onClick={() => setAsking(true)}>
        {label}
      </button>
    );
  }
  return (
    <span className="confirm">
      <button
        type="button"
        className="btn btn-small btn-danger"
        disabled={busy}
        autoFocus
        onClick={async () => {
          setBusy(true);
          try {
            await onConfirm();
          } finally {
            setBusy(false);
            setAsking(false);
          }
        }}
      >
        {busy ? "Working…" : confirmLabel}
      </button>
      <button type="button" className="btn btn-small" disabled={busy} onClick={() => setAsking(false)}>
        Cancel
      </button>
    </span>
  );
}

export function Avatar({ url, login }: { url?: string; login?: string }) {
  const initial = (login || "?").slice(0, 1).toUpperCase();
  return url ? (
    <img className="avatar" src={url} alt="" width={24} height={24} referrerPolicy="no-referrer" />
  ) : (
    <span className="avatar avatar-fallback" aria-hidden="true">
      {initial}
    </span>
  );
}
