import { useState } from "react";
import { Link } from "react-router-dom";
import { api, type APIToken } from "../api";
import { errorMessage } from "../api/client";
import { Avatar, ConfirmButton, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useSession } from "../lib/session";
import { formatDate, formatDateTime, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";

export function Account() {
  const { user } = useSession();
  const tokens = useLoad("tokens", api.listTokens);
  const [error, setError] = useState<string>();
  const [signingOut, setSigningOut] = useState(false);

  async function revoke(t: APIToken) {
    if (!t.id) return;
    setError(undefined);
    try {
      await api.deleteToken(t.id);
      await tokens.reload();
    } catch (err) {
      setError(`Could not revoke ${t.name}: ${errorMessage(err)}`);
    }
  }

  async function signOut() {
    setSigningOut(true);
    setError(undefined);
    try {
      await api.logout();
      window.location.assign("/login");
    } catch (err) {
      setError(`Could not sign out: ${errorMessage(err)}`);
      setSigningOut(false);
    }
  }

  const list = tokens.data ?? [];

  return (
    <>
      <PageHeader title="Account" />
      {error && <ErrorBanner message={error} />}

      <section className="panel account">
        <Avatar url={user.avatarUrl} login={user.login} />
        <dl>
          <dt>Login</dt>
          <dd>{user.login}</dd>
          {user.name && (
            <>
              <dt>Name</dt>
              <dd>{user.name}</dd>
            </>
          )}
          {user.email && (
            <>
              <dt>Email</dt>
              <dd>{user.email}</dd>
            </>
          )}
          <dt>Member since</dt>
          <dd>{formatDate(user.createdAt)}</dd>
          {user.platformAdmin && (
            <>
              <dt>Admin pages</dt>
              <dd>
                <Link to="/admin">Open the instance overview</Link>
              </dd>
            </>
          )}
          {user.instanceAdmin && (
            <>
              <dt>Instance role</dt>
              <dd>Administrator</dd>
            </>
          )}
        </dl>
        <button type="button" className="btn" onClick={signOut} disabled={signingOut}>
          {signingOut ? "Signing out…" : "Sign out"}
        </button>
      </section>

      <section>
        <h2>API tokens</h2>
        <p className="muted">
          Created by <code>faros login</code>. Revoking one signs that machine out.
        </p>
        {tokens.loading ? (
          <Loading label="Loading tokens" />
        ) : tokens.error && !tokens.data ? (
          <ErrorBanner message={tokens.error} onRetry={() => void tokens.reload()} />
        ) : list.length === 0 ? (
          <p className="empty-inline">
            No API tokens. Run <code>faros login</code> in a terminal to create one.
          </p>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Created</th>
                  <th scope="col">Last used</th>
                  <th scope="col">
                    <span className="visually-hidden">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {list.map((t) => (
                  <tr key={t.id}>
                    <th scope="row">{t.name}</th>
                    <td>{formatDate(t.createdAt)}</td>
                    <td title={formatDateTime(t.lastUsedAt, "")}>{timeAgo(t.lastUsedAt)}</td>
                    <td className="row-actions">
                      <ConfirmButton label="Revoke" confirmLabel={`Revoke ${t.name}`} onConfirm={() => revoke(t)} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section>
        <h2>API</h2>
        <p className="muted">
          Everything this interface does goes through the public REST API.{" "}
          <a href="/swagger" target="_blank" rel="noreferrer">
            Open the API reference
          </a>
          .
        </p>
      </section>
    </>
  );
}
