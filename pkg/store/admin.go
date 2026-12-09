package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// The instance as a whole, for the admin pages. Everything here crosses
// organizations, so it must be called with a system scope: under any other
// the tenant tables look empty and the numbers are wrong rather than refused.

// adminListLimit bounds the admin lists. An instance larger than this needs
// paging, which the lists do not have yet; they say when they were cut.
const adminListLimit = 2000

// AdminOverview is the instance in numbers.
type AdminOverview struct {
	Users, UsersNew7d, UsersNew30d, UsersActive7d          int64
	Orgs, OrgsShared, OrgsActive30d                        int64
	Runners, RunnersOnline                                 int64
	Repositories, RepositoriesEnabled, RepositoriesNew30d  int64
	Connections, Digests                                   int64
	Runs, Runs24h, Runs7d, Runs30d                         int64
	RunsQueued, RunsRunning, RunsSucceeded7d, RunsFailed7d int64
	// Days is the last 30 days, oldest first, in UTC.
	Days []AdminDay
	// RunsByKind30d counts the runs of the last 30 days by kind.
	RunsByKind30d []AdminCount
}

// AdminDay is what happened on one day.
type AdminDay struct {
	Date                       time.Time
	Runs, RunsFailed, UsersNew int64
}

// AdminCount is a named number.
type AdminCount struct {
	Name  string
	Count int64
}

// AdminOverview counts what the instance holds and what it did lately.
func (s *Store) AdminOverview(ctx context.Context) (*AdminOverview, error) {
	o := &AdminOverview{}
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM users),
		(SELECT count(*) FROM users WHERE created_at > now() - interval '7 days'),
		(SELECT count(*) FROM users WHERE created_at > now() - interval '30 days'),
		(SELECT count(*) FROM users u WHERE
			EXISTS (SELECT 1 FROM sessions x WHERE x.user_id=u.id AND x.last_seen_at > now() - interval '7 days')
			OR EXISTS (SELECT 1 FROM api_tokens t WHERE t.user_id=u.id AND t.last_used_at > now() - interval '7 days')),
		(SELECT count(*) FROM orgs),
		(SELECT count(*) FROM orgs WHERE NOT personal),
		(SELECT count(DISTINCT org_id) FROM runs WHERE created_at > now() - interval '30 days'),
		(SELECT count(*) FROM runners WHERE registered_at IS NOT NULL),
		(SELECT count(*) FROM runners WHERE registered_at IS NOT NULL AND connected AND last_seen_at > now() - $1::interval),
		(SELECT count(*) FROM repositories),
		(SELECT count(*) FROM repositories WHERE enabled),
		(SELECT count(*) FROM repositories WHERE created_at > now() - interval '30 days'),
		(SELECT count(*) FROM code_provider_connections),
		(SELECT count(*) FROM digests),
		(SELECT count(*) FROM runs),
		(SELECT count(*) FROM runs WHERE created_at > now() - interval '24 hours'),
		(SELECT count(*) FROM runs WHERE created_at > now() - interval '7 days'),
		(SELECT count(*) FROM runs WHERE created_at > now() - interval '30 days'),
		(SELECT count(*) FROM runs WHERE status='queued'),
		(SELECT count(*) FROM runs WHERE status='running'),
		(SELECT count(*) FROM runs WHERE status='succeeded' AND created_at > now() - interval '7 days'),
		(SELECT count(*) FROM runs WHERE status='failed' AND created_at > now() - interval '7 days')`,
		onlineWindow).Scan(
		&o.Users, &o.UsersNew7d, &o.UsersNew30d, &o.UsersActive7d, &o.Orgs, &o.OrgsShared, &o.OrgsActive30d,
		&o.Runners, &o.RunnersOnline, &o.Repositories, &o.RepositoriesEnabled, &o.RepositoriesNew30d,
		&o.Connections, &o.Digests, &o.Runs, &o.Runs24h, &o.Runs7d, &o.Runs30d, &o.RunsQueued, &o.RunsRunning,
		&o.RunsSucceeded7d, &o.RunsFailed7d)
	if err != nil {
		return nil, mapErr(err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT g.day::date,
			(SELECT count(*) FROM runs r WHERE r.created_at >= d AND r.created_at < d + interval '1 day'),
			(SELECT count(*) FROM runs r WHERE r.status='failed' AND r.created_at >= d AND r.created_at < d + interval '1 day'),
			(SELECT count(*) FROM users u WHERE u.created_at >= d AND u.created_at < d + interval '1 day')
		FROM generate_series(
			date_trunc('day', now() AT TIME ZONE 'UTC') - interval '29 days',
			date_trunc('day', now() AT TIME ZONE 'UTC'), interval '1 day') AS g(day),
			LATERAL (SELECT g.day AT TIME ZONE 'UTC' AS d) AS at
		ORDER BY 1`)
	if err != nil {
		return nil, mapErr(err)
	}
	if o.Days, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdminDay, error) {
		var d AdminDay
		err := row.Scan(&d.Date, &d.Runs, &d.RunsFailed, &d.UsersNew)
		return d, err
	}); err != nil {
		return nil, mapErr(err)
	}

	rows, err = s.pool.Query(ctx, `SELECT kind, count(*) FROM runs WHERE created_at > now() - interval '30 days'
		GROUP BY kind ORDER BY 2 DESC, 1`)
	if err != nil {
		return nil, mapErr(err)
	}
	if o.RunsByKind30d, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AdminCount, error) {
		var c AdminCount
		err := row.Scan(&c.Name, &c.Count)
		return c, err
	}); err != nil {
		return nil, mapErr(err)
	}
	return o, nil
}

// AdminUser is a user with how they sign in, where they belong and when they
// were last here.
type AdminUser struct {
	User
	Identities []Identity
	Orgs       []string
	LastSeenAt *time.Time
}

// Providers names the sign-in providers of the user, each once.
func (u *AdminUser) Providers() []string {
	var out []string
	for _, i := range u.Identities {
		if len(out) == 0 || out[len(out)-1] != i.Provider {
			out = append(out, i.Provider)
		}
	}
	return out
}

// AdminUsers lists everyone who signed in, newest first. truncated says the
// list was cut at the limit.
func (s *Store) AdminUsers(ctx context.Context) (users []*AdminUser, truncated bool, err error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, u.login, u.name, u.email, u.avatar_url, u.instance_admin, u.created_at,
			coalesce((SELECT array_agg(i.provider ORDER BY i.provider, i.subject) FROM identities i WHERE i.user_id=u.id), '{}'),
			coalesce((SELECT array_agg(i.subject ORDER BY i.provider, i.subject) FROM identities i WHERE i.user_id=u.id), '{}'),
			coalesce((SELECT array_agg(i.login ORDER BY i.provider, i.subject) FROM identities i WHERE i.user_id=u.id), '{}'),
			coalesce((SELECT array_agg(o.slug ORDER BY o.slug) FROM memberships m JOIN orgs o ON o.id=m.org_id WHERE m.user_id=u.id), '{}'),
			(SELECT max(seen) FROM (
				SELECT max(x.last_seen_at) AS seen FROM sessions x WHERE x.user_id=u.id
				UNION ALL SELECT max(t.last_used_at) FROM api_tokens t WHERE t.user_id=u.id) AS s)
		FROM users u ORDER BY u.created_at DESC, u.id LIMIT $1`, adminListLimit+1)
	if err != nil {
		return nil, false, mapErr(err)
	}
	users, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*AdminUser, error) {
		u := &AdminUser{}
		var providers, subjects, logins []string
		if err := row.Scan(&u.ID, &u.Login, &u.Name, &u.Email, &u.AvatarURL, &u.InstanceAdmin, &u.CreatedAt,
			&providers, &subjects, &logins, &u.Orgs, &u.LastSeenAt); err != nil {
			return nil, err
		}
		for i := range providers {
			u.Identities = append(u.Identities, Identity{Provider: providers[i], Subject: subjects[i], Login: logins[i]})
		}
		return u, nil
	})
	if err != nil {
		return nil, false, mapErr(err)
	}
	if len(users) > adminListLimit {
		users, truncated = users[:adminListLimit], true
	}
	return users, truncated, nil
}

// AdminOrg is an organization with what it holds.
type AdminOrg struct {
	ID, Slug, Name                    string
	Personal                          bool
	CreatedAt                         time.Time
	Owners                            []string
	Members                           int64
	Runners, RunnersOnline            int64
	Repositories, RepositoriesEnabled int64
	Runs, Runs30d                     int64
	LastRunAt                         *time.Time
}

// AdminOrgs lists every organization, newest first.
func (s *Store) AdminOrgs(ctx context.Context) (orgs []*AdminOrg, truncated bool, err error) {
	rows, err := s.pool.Query(ctx, `
		SELECT o.id, o.slug, o.name, o.personal, o.created_at,
			coalesce((SELECT array_agg(u.login ORDER BY u.login) FROM memberships m JOIN users u ON u.id=m.user_id
				WHERE m.org_id=o.id AND m.role='owner'), '{}'),
			(SELECT count(*) FROM memberships m WHERE m.org_id=o.id),
			(SELECT count(*) FROM runners r WHERE r.org_id=o.id AND r.registered_at IS NOT NULL),
			(SELECT count(*) FROM runners r WHERE r.org_id=o.id AND r.registered_at IS NOT NULL AND r.connected
				AND r.last_seen_at > now() - $2::interval),
			(SELECT count(*) FROM repositories p WHERE p.org_id=o.id),
			(SELECT count(*) FROM repositories p WHERE p.org_id=o.id AND p.enabled),
			(SELECT count(*) FROM runs n WHERE n.org_id=o.id),
			(SELECT count(*) FROM runs n WHERE n.org_id=o.id AND n.created_at > now() - interval '30 days'),
			(SELECT max(n.created_at) FROM runs n WHERE n.org_id=o.id)
		FROM orgs o ORDER BY o.created_at DESC, o.id LIMIT $1`, adminListLimit+1, onlineWindow)
	if err != nil {
		return nil, false, mapErr(err)
	}
	orgs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*AdminOrg, error) {
		o := &AdminOrg{}
		err := row.Scan(&o.ID, &o.Slug, &o.Name, &o.Personal, &o.CreatedAt, &o.Owners, &o.Members, &o.Runners,
			&o.RunnersOnline, &o.Repositories, &o.RepositoriesEnabled, &o.Runs, &o.Runs30d, &o.LastRunAt)
		return o, err
	})
	if err != nil {
		return nil, false, mapErr(err)
	}
	if len(orgs) > adminListLimit {
		orgs, truncated = orgs[:adminListLimit], true
	}
	return orgs, truncated, nil
}

// AdminRepository is a repository with the organization it was added to.
type AdminRepository struct {
	ID, FullName, HTMLURL, OrgSlug string
	Private, Enabled               bool
	CreatedAt                      time.Time
	Runs                           int64
	LastRunAt                      *time.Time
}

// AdminRepositories lists every repository added to an organization, newest
// first.
func (s *Store) AdminRepositories(ctx context.Context) (repos []*AdminRepository, truncated bool, err error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id, p.full_name, p.html_url, o.slug, p.private, p.enabled, p.created_at,
			(SELECT count(*) FROM runs n WHERE n.repository_id=p.id),
			(SELECT max(n.created_at) FROM runs n WHERE n.repository_id=p.id)
		FROM repositories p JOIN orgs o ON o.id=p.org_id
		ORDER BY p.created_at DESC, p.id LIMIT $1`, adminListLimit+1)
	if err != nil {
		return nil, false, mapErr(err)
	}
	repos, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*AdminRepository, error) {
		r := &AdminRepository{}
		err := row.Scan(&r.ID, &r.FullName, &r.HTMLURL, &r.OrgSlug, &r.Private, &r.Enabled, &r.CreatedAt, &r.Runs, &r.LastRunAt)
		return r, err
	})
	if err != nil {
		return nil, false, mapErr(err)
	}
	if len(repos) > adminListLimit {
		repos, truncated = repos[:adminListLimit], true
	}
	return repos, truncated, nil
}
