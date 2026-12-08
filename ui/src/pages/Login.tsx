import { useState, type FormEvent } from "react";
import { useSearchParams } from "react-router-dom";
import { api } from "../api";
import { safeRedirect } from "../api/client";
import { ErrorBanner, FarosMark, Loading } from "../components/ui";
import { useLoad } from "../lib/useLoad";

export function Login() {
  const [search] = useSearchParams();
  const redirect = safeRedirect(search.get("redirect"));
  const config = useLoad("auth-config", api.authConfig);
  const [devLogin, setDevLogin] = useState("");

  const redirectQuery = `redirect=${encodeURIComponent(redirect)}`;

  function submitDevLogin(e: FormEvent) {
    e.preventDefault();
    const login = devLogin.trim();
    if (!login) return;
    window.location.assign(`/auth/dev/login?login=${encodeURIComponent(login)}&${redirectQuery}`);
  }

  const providers = config.data?.identityProviders ?? [];
  const none = config.data && providers.length === 0 && !config.data.devLoginEnabled;

  return (
    <div className="center-screen">
      <main className="login-card">
        <h1 className="brand brand-large">
          <FarosMark />
          faros
        </h1>
        <p className="muted">Code review by your own coding harness, on your own model.</p>

        {config.loading && <Loading />}
        {config.error && <ErrorBanner message={config.error} onRetry={() => void config.reload()} />}

        {providers.map((p) => (
          <a key={p.id} className="btn btn-primary btn-block" href={`${p.loginPath}?${redirectQuery}`}>
            Sign in with {p.displayName}
          </a>
        ))}

        {config.data?.devLoginEnabled && (
          <form className="dev-login" onSubmit={submitDevLogin}>
            <p className="dev-login-note">
              <strong>Development login.</strong> Any name works, without a password. Keep this instance off the
              internet.
            </p>
            <label className="field">
              <span className="field-label">Login name</span>
              <input
                value={devLogin}
                onChange={(e) => setDevLogin(e.target.value)}
                placeholder="alice"
                autoComplete="username"
                autoCapitalize="none"
                spellCheck={false}
                required
              />
            </label>
            <button type="submit" className="btn btn-block">
              Sign in as this user
            </button>
          </form>
        )}

        {none && (
          <div className="banner banner-warn" role="alert">
            No sign-in method is configured on this instance. An administrator needs to set up the GitHub App.
          </div>
        )}
      </main>
    </div>
  );
}
