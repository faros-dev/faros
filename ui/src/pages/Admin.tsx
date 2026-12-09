import { useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { api, type AdminDay, type AdminOverview as Overview } from "../api";
import { Avatar, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { useTableFilter } from "../components/filter";
import { useSession } from "../lib/session";
import { formatDate, timeAgo } from "../lib/time";
import { useLoad } from "../lib/useLoad";

const POLL_MS = 30000;
/** The lists are cut at this many rows by the server. */
const CUT_NOTE = "The list is longer than the server sends at once; the oldest are left out.";

/** Counts travel as strings: they are 64-bit on the wire. */
function n(value: string | undefined): number {
  return Number(value ?? 0) || 0;
}

const count = new Intl.NumberFormat();
const dayLabel = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short", timeZone: "UTC" });

function plural(value: number, one: string, many = `${one}s`): string {
  return `${count.format(value)} ${value === 1 ? one : many}`;
}

/** The admin pages are for the users the server was started with; everyone else is told so. */
function AdminOnly({ children }: { children: ReactNode }) {
  const { user } = useSession();
  if (!user.platformAdmin) {
    return (
      <div className="empty">
        <h1>Not available</h1>
        <p className="muted">
          These pages show the whole instance and are open only to the users it was started with as{" "}
          <code>--admin-users</code>.
        </p>
        <Link className="btn" to="/">
          Go home
        </Link>
      </div>
    );
  }
  return <>{children}</>;
}

function Stat({ label, value, detail }: { label: string; value: number; detail?: string }) {
  return (
    <div className="stat">
      <span className="stat-label">{label}</span>
      <span className="stat-value">{count.format(value)}</span>
      {detail && <span className="stat-detail muted">{detail}</span>}
    </div>
  );
}

/** Runs per day as bars, with the day under the pointer read out above them. */
function RunsByDay({ days }: { days: AdminDay[] }) {
  const [hover, setHover] = useState<number>();
  const max = Math.max(1, ...days.map((d) => n(d.runs)));
  const total = days.reduce((sum, d) => sum + n(d.runs), 0);
  const shown = hover !== undefined ? days[hover] : undefined;
  const label = (d: AdminDay) => dayLabel.format(new Date(`${d.date}T00:00:00Z`));
  const describe = (d: AdminDay) =>
    `${label(d)}: ${plural(n(d.runs), "run")}${n(d.runsFailed) > 0 ? `, ${count.format(n(d.runsFailed))} failed` : ""}`;

  return (
    <section className="panel">
      <div className="chart-head">
        <h2>Runs per day</h2>
        <span className="muted chart-readout">
          {shown ? describe(shown) : `${plural(total, "run")} in the last ${days.length} days (UTC)`}
        </span>
      </div>
      {total === 0 ? (
        <p className="empty-inline">No runs in the last {days.length} days.</p>
      ) : (
        <>
          <div className="bars" role="img" aria-label={`Runs per day over the last ${days.length} days; the most in one day was ${max}`}>
            <span className="bars-max muted">{count.format(max)}</span>
            {days.map((d, i) => (
              <div
                key={d.date}
                className={`bar-slot${hover === i ? " bar-slot-on" : ""}`}
                title={describe(d)}
                onMouseEnter={() => setHover(i)}
                onMouseLeave={() => setHover(undefined)}
              >
                {n(d.runs) > 0 && <div className="bar" style={{ height: `${Math.max(2, (n(d.runs) / max) * 100)}%` }} />}
              </div>
            ))}
          </div>
          <div className="bars-axis muted">
            <span>{days.length > 0 && label(days[0])}</span>
            <span>{days.length > 0 && label(days[days.length - 1])}</span>
          </div>
          <details className="chart-table">
            <summary>Show as a table</summary>
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Day</th>
                    <th scope="col" className="num">
                      Runs
                    </th>
                    <th scope="col" className="num">
                      Failed
                    </th>
                    <th scope="col" className="num">
                      New users
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {[...days].reverse().map((d) => (
                    <tr key={d.date}>
                      <th scope="row">{label(d)}</th>
                      <td className="num">{count.format(n(d.runs))}</td>
                      <td className="num">{count.format(n(d.runsFailed))}</td>
                      <td className="num">{count.format(n(d.usersNew))}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </details>
        </>
      )}
    </section>
  );
}

const KIND_LABELS: Record<string, string> = {
  review: "Reviews",
  follow_up: "Follow-ups",
  iteration: "Work on own pull requests",
  digest: "Digests",
};

function OverviewBody({ o }: { o: Overview }) {
  const finished = n(o.runsSucceeded7d) + n(o.runsFailed7d);
  const kinds = o.runsByKind30d ?? [];
  return (
    <>
      <div className="stat-grid">
        <Stat
          label="Users"
          value={n(o.users)}
          detail={`${count.format(n(o.usersNew7d))} new in 7 days, ${count.format(n(o.usersNew30d))} in 30 · ${count.format(n(o.usersActive7d))} active in 7 days`}
        />
        <Stat
          label="Organizations"
          value={n(o.orgs)}
          detail={`${count.format(n(o.orgsShared))} shared, the rest personal · ${count.format(n(o.orgsActive30d))} ran something in 30 days`}
        />
        <Stat label="Runners" value={n(o.runners)} detail={`${count.format(n(o.runnersOnline))} online now`} />
        <Stat
          label="Repositories"
          value={n(o.repositories)}
          detail={`${count.format(n(o.repositoriesEnabled))} switched on · ${count.format(n(o.repositoriesNew30d))} added in 30 days`}
        />
        <Stat
          label="Runs"
          value={n(o.runs)}
          detail={`${count.format(n(o.runs24h))} in 24 hours, ${count.format(n(o.runs7d))} in 7 days, ${count.format(n(o.runs30d))} in 30`}
        />
        <Stat
          label="In flight"
          value={n(o.runsQueued) + n(o.runsRunning)}
          detail={`${count.format(n(o.runsRunning))} running, ${count.format(n(o.runsQueued))} waiting for a runner`}
        />
        <Stat
          label="Failed in 7 days"
          value={n(o.runsFailed7d)}
          detail={
            finished > 0
              ? `${Math.round((n(o.runsFailed7d) / finished) * 100)}% of the ${count.format(finished)} that ended with a result`
              : "nothing ended with a result"
          }
        />
        <Stat label="Connections" value={n(o.connections)} detail={`GitHub Apps and tokens · ${plural(n(o.digests), "digest")}`} />
      </div>

      <RunsByDay days={o.days ?? []} />

      {kinds.length > 0 && (
        <section>
          <h2>Runs in the last 30 days, by kind</h2>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Kind</th>
                  <th scope="col" className="num">
                    Runs
                  </th>
                </tr>
              </thead>
              <tbody>
                {kinds.map((k) => (
                  <tr key={k.name}>
                    <th scope="row">{KIND_LABELS[k.name ?? ""] ?? k.name}</th>
                    <td className="num">{count.format(n(k.count))}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  );
}

export function AdminOverview() {
  return (
    <AdminOnly>
      <AdminOverviewPage />
    </AdminOnly>
  );
}

function AdminOverviewPage() {
  const overview = useLoad("admin:overview", api.adminOverview, POLL_MS);
  return (
    <>
      <PageHeader
        title="Instance"
        description={`Everything on this instance, across organizations.${overview.data?.version ? ` Server ${overview.data.version}.` : ""}`}
      />
      {overview.loading ? (
        <Loading label="Loading the overview" />
      ) : !overview.data ? (
        <ErrorBanner message={overview.error ?? "Could not load the overview."} onRetry={() => void overview.reload()} />
      ) : (
        <>
          {overview.error && <ErrorBanner message={overview.error} onRetry={() => void overview.reload()} />}
          <OverviewBody o={overview.data} />
        </>
      )}
    </>
  );
}

export function AdminUsers() {
  return (
    <AdminOnly>
      <AdminUsersPage />
    </AdminOnly>
  );
}

function AdminUsersPage() {
  const load = useLoad("admin:users", api.adminUsers);
  const list = load.data?.users ?? [];
  const filter = useTableFilter(list, {
    noun: "users",
    text: (u) => [u.user?.login, u.user?.name, u.user?.email, ...(u.orgs ?? [])],
    facets: [
      {
        key: "provider",
        label: "Signs in with",
        options: [...new Set(list.flatMap((u) => u.providers ?? []))]
          .sort()
          .map((p) => ({ value: p, label: p, test: (u) => (u.providers ?? []).includes(p) })),
      },
    ],
  });
  return (
    <>
      <PageHeader title="Users" description="Everyone who has signed in to this instance, newest first." />
      {load.loading ? (
        <Loading label="Loading users" />
      ) : !load.data ? (
        <ErrorBanner message={load.error ?? "Could not load the users."} onRetry={() => void load.reload()} />
      ) : (
        <>
          {load.data.truncated && <p className="muted">{CUT_NOTE}</p>}
          {filter.bar}
          {filter.rows.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">User</th>
                    <th scope="col">Email</th>
                    <th scope="col">Signs in with</th>
                    <th scope="col">Organizations</th>
                    <th scope="col">Signed up</th>
                    <th scope="col">Last seen</th>
                  </tr>
                </thead>
                <tbody>
                  {filter.rows.map((u) => (
                    <tr key={u.user?.id}>
                      <th scope="row">
                        <span className="member">
                          <Avatar url={u.user?.avatarUrl} login={u.user?.login} />
                          <span>
                            {u.user?.login}
                            {u.user?.platformAdmin && <span className="muted"> (admin user)</span>}
                            {u.user?.name && <span className="member-name muted">{u.user.name}</span>}
                          </span>
                        </span>
                      </th>
                      <td>{u.user?.email || "—"}</td>
                      <td>{(u.providers ?? []).join(", ") || "—"}</td>
                      <td className="wrap-cell">{(u.orgs ?? []).join(", ") || "—"}</td>
                      <td>{formatDate(u.user?.createdAt)}</td>
                      <td>{timeAgo(u.lastSeenAt)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}

export function AdminOrgs() {
  return (
    <AdminOnly>
      <AdminOrgsPage />
    </AdminOnly>
  );
}

function AdminOrgsPage() {
  const load = useLoad("admin:orgs", api.adminOrgs);
  const list = load.data?.orgs ?? [];
  const filter = useTableFilter(list, {
    noun: "organizations",
    text: (o) => [o.slug, o.name, ...(o.owners ?? [])],
    facets: [
      {
        key: "kind",
        label: "Kind",
        options: [
          { value: "shared", label: "Shared", test: (o) => !o.personal },
          { value: "personal", label: "Personal", test: (o) => !!o.personal },
        ],
      },
      {
        key: "runners",
        label: "Runners",
        options: [
          { value: "online", label: "Online now", test: (o) => n(o.runnersOnline) > 0 },
          { value: "offline", label: "None online", test: (o) => n(o.runners) > 0 && n(o.runnersOnline) === 0 },
          { value: "none", label: "No runner", test: (o) => n(o.runners) === 0 },
        ],
      },
    ],
  });
  return (
    <>
      <PageHeader title="Organizations" description="Every organization on this instance and what it holds, newest first." />
      {load.loading ? (
        <Loading label="Loading organizations" />
      ) : !load.data ? (
        <ErrorBanner message={load.error ?? "Could not load the organizations."} onRetry={() => void load.reload()} />
      ) : (
        <>
          {load.data.truncated && <p className="muted">{CUT_NOTE}</p>}
          {filter.bar}
          {filter.rows.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Organization</th>
                    <th scope="col">Owners</th>
                    <th scope="col" className="num">
                      Members
                    </th>
                    <th scope="col" className="num">
                      Runners
                    </th>
                    <th scope="col" className="num">
                      Repositories
                    </th>
                    <th scope="col" className="num">
                      Runs
                    </th>
                    <th scope="col" className="num">
                      In 30 days
                    </th>
                    <th scope="col">Last run</th>
                    <th scope="col">Created</th>
                  </tr>
                </thead>
                <tbody>
                  {filter.rows.map((o) => (
                    <tr key={o.id}>
                      <th scope="row">
                        {o.slug}
                        {o.personal && <span className="muted"> (personal)</span>}
                        {o.name && o.name !== o.slug && <span className="member-name muted">{o.name}</span>}
                      </th>
                      <td className="wrap-cell">{(o.owners ?? []).join(", ") || "—"}</td>
                      <td className="num">{count.format(n(o.members))}</td>
                      <td className="num">
                        {n(o.runners) === 0 ? "—" : `${count.format(n(o.runnersOnline))} of ${count.format(n(o.runners))} online`}
                      </td>
                      <td className="num">
                        {n(o.repositories) === 0 ? "—" : `${count.format(n(o.repositoriesEnabled))} of ${count.format(n(o.repositories))} on`}
                      </td>
                      <td className="num">{count.format(n(o.runs))}</td>
                      <td className="num">{count.format(n(o.runs30d))}</td>
                      <td>{timeAgo(o.lastRunAt)}</td>
                      <td>{formatDate(o.createdAt)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}

export function AdminRepositories() {
  return (
    <AdminOnly>
      <AdminRepositoriesPage />
    </AdminOnly>
  );
}

function AdminRepositoriesPage() {
  const load = useLoad("admin:repositories", api.adminRepositories);
  const list = load.data?.repositories ?? [];
  const filter = useTableFilter(list, {
    noun: "repositories",
    text: (r) => [r.fullName, r.orgSlug],
    facets: [
      {
        key: "review",
        label: "Review",
        options: [
          { value: "on", label: "Switched on", test: (r) => !!r.enabled },
          { value: "off", label: "Switched off", test: (r) => !r.enabled },
        ],
      },
      {
        key: "visibility",
        label: "Visibility",
        options: [
          { value: "private", label: "Private", test: (r) => !!r.private },
          { value: "public", label: "Public", test: (r) => !r.private },
        ],
      },
    ],
  });
  return (
    <>
      <PageHeader title="Repositories" description="Every repository added to an organization on this instance, newest first." />
      {load.loading ? (
        <Loading label="Loading repositories" />
      ) : !load.data ? (
        <ErrorBanner message={load.error ?? "Could not load the repositories."} onRetry={() => void load.reload()} />
      ) : (
        <>
          {load.data.truncated && <p className="muted">{CUT_NOTE}</p>}
          {filter.bar}
          {filter.rows.length === 0 ? (
            filter.none
          ) : (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Repository</th>
                    <th scope="col">Organization</th>
                    <th scope="col">Visibility</th>
                    <th scope="col">Review</th>
                    <th scope="col" className="num">
                      Runs
                    </th>
                    <th scope="col">Last run</th>
                    <th scope="col">Added</th>
                  </tr>
                </thead>
                <tbody>
                  {filter.rows.map((r) => (
                    <tr key={r.id}>
                      <th scope="row">
                        {r.htmlUrl ? (
                          <a href={r.htmlUrl} target="_blank" rel="noreferrer">
                            {r.fullName}
                          </a>
                        ) : (
                          r.fullName
                        )}
                      </th>
                      <td>{r.orgSlug}</td>
                      <td>{r.private ? "Private" : "Public"}</td>
                      <td>{r.enabled ? "On" : "Off"}</td>
                      <td className="num">{count.format(n(r.runs))}</td>
                      <td>{timeAgo(r.lastRunAt)}</td>
                      <td>{formatDate(r.createdAt)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}
