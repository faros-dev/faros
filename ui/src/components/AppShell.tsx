import { useEffect, useMemo, useState } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate, useParams } from "react-router-dom";
import { api } from "../api";
import { errorMessage } from "../api/client";
import { preferredOrg, rememberOrg, SessionContext, sortOrgs } from "../lib/session";
import { useLoad } from "../lib/useLoad";
import { Avatar, ErrorBanner, Loading } from "./ui";

const GROUPS = [
  {
    label: "Review",
    sections: [
      { path: "runs", label: "Runs" },
      { path: "pull-requests", label: "Pull requests" },
      { path: "repositories", label: "Repositories" },
      { path: "rules", label: "Rules" },
      { path: "prompts", label: "Prompts" },
      { path: "skills", label: "Skills" },
    ],
  },
  {
    label: "Setup",
    sections: [
      { path: "setup", label: "Get started" },
      { path: "runners", label: "Runners" },
      { path: "github-apps", label: "GitHub Apps" },
      { path: "model-credentials", label: "Model credentials" },
      { path: "members", label: "Members" },
      { path: "settings", label: "Settings" },
    ],
  },
];
const SECTIONS = GROUPS.flatMap((g) => g.sections);
const NEW_ORG = "__new__";

export function AppShell() {
  const params = useParams();
  const location = useLocation();
  const navigate = useNavigate();

  const me = useLoad("me", api.me);
  const orgsLoad = useLoad("orgs", api.listOrgs);
  const orgs = useMemo(() => sortOrgs(orgsLoad.data ?? []), [orgsLoad.data]);

  const [signOutError, setSignOutError] = useState<string>();

  const urlOrg = params.org;
  const currentOrg = urlOrg ? orgs.find((o) => o.slug === urlOrg) : preferredOrg(orgs);

  useEffect(() => {
    if (urlOrg && currentOrg?.slug) rememberOrg(currentOrg.slug);
  }, [urlOrg, currentOrg?.slug]);

  if (me.loading || orgsLoad.loading) {
    return (
      <div className="center-screen">
        <Loading />
      </div>
    );
  }
  if (!me.data || !orgsLoad.data) {
    return (
      <div className="center-screen">
        <ErrorBanner
          message={me.error ?? orgsLoad.error ?? "Could not load your account."}
          onRetry={() => {
            void me.reload();
            void orgsLoad.reload();
          }}
        />
      </div>
    );
  }

  const user = me.data;

  async function signOut() {
    setSignOutError(undefined);
    try {
      await api.logout();
    } catch (err) {
      // A failed logout leaves the session alive, so stay here and say so.
      setSignOutError(`Could not sign out: ${errorMessage(err)}`);
      return;
    }
    window.location.assign("/login");
  }

  function switchOrg(value: string) {
    if (value === NEW_ORG) {
      navigate("/orgs/new");
      return;
    }
    // Stay on the same section when it exists for every organization.
    const last = location.pathname.split("/").pop();
    const section = SECTIONS.some((s) => s.path === last) ? last : "runs";
    navigate(`/orgs/${encodeURIComponent(value)}/${section}`);
  }

  const orgPath = currentOrg?.slug ? `/orgs/${encodeURIComponent(currentOrg.slug)}` : undefined;

  return (
    <SessionContext.Provider value={{ user, orgs, reloadOrgs: orgsLoad.reload }}>
      <div className="shell">
        <header className="topbar">
          <Link to="/" className="brand">
            reagent
          </Link>
          <label className="org-switcher">
            <span className="visually-hidden">Organization</span>
            <select
              value={location.pathname === "/orgs/new" ? NEW_ORG : (currentOrg?.slug ?? "")}
              onChange={(e) => switchOrg(e.target.value)}
            >
              {!currentOrg && location.pathname !== "/orgs/new" && <option value="">Select organization</option>}
              {orgs.map((o) => (
                <option key={o.id} value={o.slug}>
                  {o.name || o.slug}
                  {o.personal ? " (personal)" : ""}
                </option>
              ))}
              <option value={NEW_ORG}>New organization…</option>
            </select>
          </label>
          <span className="topbar-spacer" />
          <details className="user-menu" key={location.key}>
            <summary>
              <Avatar url={user.avatarUrl} login={user.login} />
              <span className="user-menu-login">{user.login}</span>
            </summary>
            <div className="menu">
              <Link to="/account">Account</Link>
              <button type="button" onClick={signOut}>
                Sign out
              </button>
            </div>
          </details>
        </header>

        <div className="body">
          <nav className="sidebar" aria-label="Organization">
            {GROUPS.map((group) => (
              <div key={group.label} className="nav-group" role="group" aria-label={group.label}>
                <span className="nav-group-label" aria-hidden="true">
                  {group.label}
                </span>
                {group.sections.map((s) =>
                  orgPath ? (
                    <NavLink key={s.path} to={`${orgPath}/${s.path}`}>
                      {s.label}
                    </NavLink>
                  ) : (
                    <span key={s.path} className="nav-disabled">
                      {s.label}
                    </span>
                  ),
                )}
              </div>
            ))}
          </nav>

          <main className="content">
            {signOutError && <ErrorBanner message={signOutError} />}
            {urlOrg && !currentOrg ? (
              <div className="empty">
                <h1>Organization not found</h1>
                <p className="muted">
                  There is no organization <code>{urlOrg}</code>, or you are not a member of it.
                </p>
                <Link className="btn" to="/">
                  Go to your organizations
                </Link>
              </div>
            ) : (
              <Outlet />
            )}
          </main>
        </div>
      </div>
    </SessionContext.Provider>
  );
}
