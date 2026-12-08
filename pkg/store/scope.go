package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Row-level security is the second barrier between tenants. The first is that
// every query names the organization it is for. The second is in the database:
// tables that hold an organization's data carry a policy that only shows rows
// of the organization the connection is currently scoped to, so a query that
// forgets its WHERE clause, or is handed another organization's ID, finds
// nothing instead of someone else's data.
//
// The scope travels in the context and is applied to the connection when it
// leaves the pool. There are three:
//
//   - WithOrg: one organization. Used for every API request that names one.
//   - WithoutOrg: no organization. Tenant tables look empty. Used for API
//     requests that do not name one, including unauthenticated ones.
//   - AsSystem: no restriction. Used by the server's own work, which crosses
//     organizations by nature: the dispatcher, webhooks, sign-in, migrations.
//
// A context with no scope is refused, so a new code path cannot end up
// unrestricted by forgetting to choose.
//
// Policies do not apply to the role that owns the tables, nor to superusers,
// which is what the server connects as. The two restricted scopes therefore
// switch the connection to TenantRole, an unprivileged role that can do
// nothing but read and write rows the policies let through.

// TenantRole is the database role restricted scopes run as. Migrations create
// it; see migrations/0007_row_level_security.sql. The name predates the
// rename from reagent and stays: databases already carry the role.
const TenantRole = "reagent_tenant"

// ErrNoScope is returned for a query whose context carries no scope.
var ErrNoScope = errors.New("store: the context has no database scope; use WithOrg, WithoutOrg or AsSystem")

type scopeKind int

const (
	scopeSystem scopeKind = iota + 1
	scopeOrg
	scopeNoOrg
)

type scope struct {
	kind  scopeKind
	orgID string
}

type scopeKey struct{}

// WithOrg limits queries made with the returned context to one organization.
func WithOrg(ctx context.Context, orgID string) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope{kind: scopeOrg, orgID: orgID})
}

// WithoutOrg lets queries made with the returned context see no
// organization's data at all. Users, sessions and organization membership are
// not tenant data and stay readable.
func WithoutOrg(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope{kind: scopeNoOrg})
}

// AsSystem lifts the restriction for queries made with the returned context.
// Each use is a place where tenant isolation rests on the code alone, so it
// belongs only where the work is not on behalf of one organization, or after
// an explicit check that the caller may act on shared data.
func AsSystem(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope{kind: scopeSystem})
}

// connScopeKey is where a connection remembers the scope last applied to it.
// Like reagent.org_id below and in the migrations, it keeps the name the
// project had when the policies were written.
const connScopeKey = "reagent.scope"

// prepareConn applies the context's scope to a connection leaving the pool.
// The scope is session state, so it is set on every acquisition and never
// assumed from whoever held the connection before; the note kept on the
// connection only saves the round trip when nothing changes.
func prepareConn(ctx context.Context, conn *pgx.Conn) (bool, error) {
	sc, ok := ctx.Value(scopeKey{}).(scope)
	if !ok {
		return true, ErrNoScope
	}
	role, org := "none", ""
	switch sc.kind {
	case scopeOrg:
		if sc.orgID == "" {
			return true, errors.New("store: WithOrg was given an empty organization ID")
		}
		role, org = TenantRole, sc.orgID
	case scopeNoOrg:
		role = TenantRole
	}
	want := role + "/" + org
	data := conn.PgConn().CustomData()
	if data[connScopeKey] == want {
		return true, nil
	}
	// Forget the note first: if the statement fails halfway the connection's
	// state is unknown, and it is destroyed below.
	delete(data, connScopeKey)
	if _, err := conn.Exec(ctx, `SELECT set_config('role', $1, false), set_config('reagent.org_id', $2, false)`, role, org); err != nil {
		return false, fmt.Errorf("set database scope: %w", err)
	}
	data[connScopeKey] = want
	return true, nil
}

// checkTenantRole verifies, after migrations, that restricted scopes will
// work and will restrict.
func (s *Store) checkTenantRole(ctx context.Context) error {
	var privileged bool
	err := s.pool.QueryRow(ctx, `SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname=$1`, TenantRole).Scan(&privileged)
	if err != nil {
		return fmt.Errorf("look up database role %s: %w", TenantRole, mapErr(err))
	}
	if privileged {
		return fmt.Errorf("database role %s is a superuser or has BYPASSRLS, which switches tenant isolation off; remove those attributes", TenantRole)
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('role', $1, true)`, TenantRole); err != nil {
			var user string
			_ = s.pool.QueryRow(ctx, `SELECT current_user`).Scan(&user)
			return fmt.Errorf("the database user cannot switch to role %s (%w); as a database administrator run: GRANT %s TO %s",
				TenantRole, err, TenantRole, pgx.Identifier{user}.Sanitize())
		}
		return nil
	})
}
