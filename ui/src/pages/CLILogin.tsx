import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { api, type CLILogin as CLILoginRequest } from "../api";
import { ApiError, errorMessage } from "../api/client";
import { ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useSession } from "../lib/session";
import { parseTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";

function CodeForm({ initial }: { initial?: string }) {
  const [, setSearch] = useSearchParams();
  const [code, setCode] = useState(initial ?? "");

  function submit(e: FormEvent) {
    e.preventDefault();
    const value = code.trim().toUpperCase();
    if (value) setSearch({ code: value });
  }

  return (
    <form className="panel form" onSubmit={submit}>
      <label className="field field-narrow">
        <span className="field-label">Code shown in your terminal</span>
        <input
          className="code-input"
          value={code}
          onChange={(e) => setCode(e.target.value)}
          placeholder="ABCD-1234"
          autoCapitalize="characters"
          autoComplete="off"
          spellCheck={false}
          required
          autoFocus
        />
      </label>
      <div className="form-actions">
        <button type="submit" className="btn btn-primary" disabled={!code.trim()}>
          Continue
        </button>
      </div>
    </form>
  );
}

function Approval({ code }: { code: string }) {
  const { user } = useSession();
  const [approved, setApproved] = useState<CLILoginRequest>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [notFound, setNotFound] = useState(false);

  const login = useLoad(`cli-login:${code}`, async () => {
    try {
      return await api.getCLILogin(code);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        setNotFound(true);
        return undefined;
      }
      throw err;
    }
  });

  async function approve() {
    setBusy(true);
    setError(undefined);
    try {
      setApproved(await api.approveCLILogin(code));
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) setNotFound(true);
      else setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  if (login.loading) return <Loading label="Looking up the login request" />;
  if (login.error && !login.data) return <ErrorBanner message={login.error} onRetry={() => void login.reload()} />;

  const request = approved ?? login.data;
  const expiresAt = parseTime(request?.expiresAt);
  const expired = !request?.approved && expiresAt !== null && expiresAt.getTime() < Date.now();

  if (notFound || !request || expired) {
    return (
      <>
        <div className="banner banner-warn" role="alert">
          {expired
            ? "This login request has expired."
            : "No pending login request matches this code. It may have expired or been mistyped."}{" "}
          Run <code>reagent login</code> again to get a new code.
        </div>
        <CodeForm />
      </>
    );
  }

  if (request.approved) {
    return (
      <div className="panel">
        <p className="banner banner-ok" role="status">
          Approved. <strong>{request.machineName || "The machine"}</strong> is now signed in as <strong>{user.login}</strong>.
        </p>
        <p>Return to your terminal; the CLI finishes on its own within a few seconds. You can close this tab.</p>
        <p className="muted">
          The machine received an API token. You can revoke it at any time under <Link to="/account">Account</Link>.
        </p>
      </div>
    );
  }

  return (
    <div className="panel">
      {error && <ErrorBanner message={error} />}
      <dl className="cli-request">
        <dt>Code</dt>
        <dd className="code-display">{request.userCode ?? code}</dd>
        <dt>Machine</dt>
        <dd>{request.machineName || <span className="muted">not reported</span>}</dd>
        <dt>Signs in as</dt>
        <dd>{user.login}</dd>
        {expiresAt && (
          <>
            <dt>Expires</dt>
            <dd>{timeAgo(request.expiresAt)}</dd>
          </>
        )}
      </dl>
      <p>
        Approve only if the code matches the one in your terminal and you started this login yourself. Approving gives
        that machine full access to your account through an API token.
      </p>
      <div className="form-actions">
        <button type="button" className="btn btn-primary" onClick={approve} disabled={busy}>
          {busy ? "Approving…" : "Approve"}
        </button>
        <Link className="btn" to="/">
          Cancel
        </Link>
      </div>
    </div>
  );
}

export function CLILogin() {
  const [search] = useSearchParams();
  const code = (search.get("code") ?? "").trim();

  return (
    <>
      <PageHeader title="Sign in to the CLI" description="Connect a terminal session to your reagent account." />
      {code ? <Approval key={code} code={code} /> : <CodeForm />}
    </>
  );
}
