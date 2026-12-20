import { useEffect, useMemo, useState } from "react";
import { Link, NavLink, Outlet, useLocation, useNavigate, useParams } from "react-router-dom";
import { api } from "../api";
import { errorMessage } from "../api/client";
import { preferredOrg, rememberOrg, SessionContext, sortOrgs } from "../lib/session";
import { VIEWS_CHANGED } from "../lib/tracker";
import { useLoad } from "../lib/useLoad";
import { Avatar, ErrorBanner, FarosMark, Loading } from "./ui";

const GROUPS = [
  {
    label: "Track",
    sections: [
      { path: "issues", label: "Issues" },
      { path: "pulls", label: "Pull requests" },
    ],
  },
  {
    label: "Review",
    sections: [
      { path: "runs", label: "Runs" },
      { path: "follow-ups", label: "Follow-ups" },
      { path: "digests", label: "Digests" },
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
/** The whole instance, shown only to the server's admin users. */
const ADMIN_SECTIONS = [
  { path: "/admin", label: "Overview" },
  { path: "/admin/users", label: "Users" },
  { path: "/admin/orgs", label: "Organizations" },
  { path: "/admin/repositories", label: "Repositories" },
];
const SECTIONS = GROUPS.flatMap((g) => g.sections);
const NEW_ORG = "__new__";
const RAIL_POLL_MS = 10000;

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

  // What the rail says next to Runners. A failed load only leaves the count
  // out, so its error is not shown.
  const activeSlug = currentOrg?.slug ?? "";
  const runnersLoad = useLoad(
    `rail-runners:${activeSlug}`,
    async () => (activeSlug ? ((await api.listRunnersInfo(activeSlug)).runners ?? []) : []),
    RAIL_POLL_MS,
  );
  const registered = (runnersLoad.data ?? []).filter((r) => r.status !== "STATUS_PENDING");

  // Pinned views are listed under their page. A failed load only leaves them out.
  const viewsLoad = useLoad(`rail-views:${activeSlug}`, async () =>
    activeSlug ? (await api.listSavedViews(activeSlug)).filter((v) => v.pinned) : [],
  );
  const reloadViews = viewsLoad.reload;
  useEffect(() => {
    const onChange = () => void reloadViews();
    window.addEventListener(VIEWS_CHANGED, onChange);
    return () => window.removeEventListener(VIEWS_CHANGED, onChange);
  }, [reloadViews]);
  const online = registered.filter((r) => r.status === "STATUS_ONLINE").length;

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

  const pages: Record<string, string> = { issues: "SAVED_VIEW_PAGE_ISSUES", pulls: "SAVED_VIEW_PAGE_PULL_REQUESTS" };
  const pinnedFor = (path: string) => (viewsLoad.data ?? []).filter((v) => pages[path] && v.page === pages[path]);
  const viewActive = (path: string, query: string) =>
    location.pathname === `${orgPath}/${path}` && location.search.replace(/^\?/, "") === query;
  const pinnedActive = (path: string) => pinnedFor(path).some((v) => viewActive(path, v.query ?? ""));

  return (
    <SessionContext.Provider value={{ user, orgs, reloadOrgs: orgsLoad.reload }}>
      <div className="shell">
        <aside className="rail">
          <div className="rail-top">
            <Link to="/" className="brand">
              <FarosMark />
              faros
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
          </div>

          <nav className="nav" aria-label="Sections">
            {GROUPS.map((group) => (
              <div key={group.label} className="nav-group" role="group" aria-label={group.label}>
                <span className="nav-group-label" aria-hidden="true">
                  {group.label}
                </span>
                {group.sections.map((s) =>
                  orgPath ? (
                    <div key={s.path} className="nav-item">
                      <NavLink
                        to={`${orgPath}/${s.path}`}
                        // A pinned view of the page is the active link while it is shown.
                        className={({ isActive }) =>
                          isActive && !pinnedActive(s.path) ? "active" : undefined
                        }
                      >
                        {s.label}
                        {s.path === "runners" && registered.length > 0 && (
                          <span className="nav-count">
                            {online} of {registered.length} online
                          </span>
                        )}
                      </NavLink>
                      {pinnedFor(s.path).map((v) => (
                        <Link
                          key={v.id}
                          to={`${orgPath}/${s.path}?${v.query ?? ""}`}
                          className={`nav-sub${viewActive(s.path, v.query ?? "") ? " active" : ""}`}
                        >
                          {v.name}
                        </Link>
                      ))}
                    </div>
                  ) : (
                    <span key={s.path} className="nav-disabled">
                      {s.label}
                    </span>
                  ),
                )}
              </div>
            ))}
            {user.platformAdmin && (
              <div className="nav-group" role="group" aria-label="Instance">
                <span className="nav-group-label" aria-hidden="true">
                  Instance
                </span>
                {ADMIN_SECTIONS.map((s) => (
                  <NavLink key={s.path} to={s.path} end>
                    {s.label}
                  </NavLink>
                ))}
              </div>
            )}
          </nav>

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
        </aside>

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
    </SessionContext.Provider>
  );
}
