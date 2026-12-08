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
 * The Faros mark: a lighthouse whose lantern is a status pad, lit, with its
 * beam. The tower takes the text colour; the lantern and beam are lamplight.
 */
export function FarosMark({ className }: { className?: string }) {
  return (
    <svg className={className ?? "brand-mark"} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <polygon className="brand-beam" points="14.5,5.6 24,1.8 24,12.2 14.5,8.4" />
      <path d="M8.8 4.3 12 1.3l3.2 3z" fill="currentColor" />
      <rect className="brand-lamp" x="9.6" y="4.6" width="4.8" height="4.8" rx="1" />
      <rect x="8.2" y="9.6" width="7.6" height="1.5" rx="0.4" fill="currentColor" />
      <path d="M9.7 11.6h4.6l1.5 10.9H8.2z" fill="currentColor" />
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
