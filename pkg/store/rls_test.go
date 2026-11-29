package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Every table that names an organization must have row-level security, and so
// must the tables that hang off one. A new table with an org_id fails this
// test until a migration gives it a policy or it is listed here with a reason.
func TestRLSCoversEveryTenantTable(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())

	exempt := map[string]string{
		"memberships": "read to decide which organization a request may be scoped to",
	}
	children := []string{"run_log", "findings", "prompt_versions", "rule_skills"}

	rows, err := s.pool.Query(ctx, `
		SELECT c.relname, c.relrowsecurity,
			(SELECT count(*) FROM pg_policy p WHERE p.polrelid = c.oid),
			EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'org_id' AND NOT a.attisdropped)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND c.relkind = 'r'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	secured := map[string]bool{}
	for rows.Next() {
		var name string
		var enabled, hasOrg bool
		var policies int
		if err := rows.Scan(&name, &enabled, &policies, &hasOrg); err != nil {
			t.Fatal(err)
		}
		secured[name] = enabled && policies > 0
		if hasOrg && !secured[name] && exempt[name] == "" {
			t.Errorf("table %s has an org_id but no row-level security", name)
		}
		if enabled && policies == 0 {
			t.Errorf("table %s has row-level security switched on but no policy, so nobody but the owner can use it", name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, name := range children {
		if !secured[name] {
			t.Errorf("table %s holds an organization's data through its parent but has no row-level security", name)
		}
	}
}

// isolation checks, on any store, that the database keeps two organizations
// apart even when the query itself would not.
func isolation(t *testing.T, s *Store) {
	t.Helper()
	sys := AsSystem(context.Background())
	alice, bob := newFixture(t, s, "alice"), newFixture(t, s, "bob")
	asAlice, asBob := WithOrg(sys, alice.org.ID), WithOrg(sys, bob.org.ID)

	runner, _, err := s.CreateRunner(asAlice, alice.org.ID, "laptop", nil, 1, false, nil, time.Hour)
	if err != nil {
		t.Fatalf("create a runner in the organization's own scope: %v", err)
	}
	run, _, _ := alice.queue(t, 1, "sha", "manual")
	if err := s.AppendRunLog(sys, run.ID, "info", "secret output"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePrompt(asAlice, alice.org.ID, "p", "alice's instructions", alice.user.ID); err != nil {
		t.Fatal(err)
	}

	// The same calls, correct in every argument, from another organization's
	// scope. The org_id in the query matches the row; only the policy stops it.
	if _, err := s.GetRunner(asBob, alice.org.ID, runner.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob's scope read alice's runner: %v", err)
	}
	if got, err := s.ListRunners(asBob, alice.org.ID); err != nil || len(got) != 0 {
		t.Errorf("bob's scope listed alice's runners: %v, %v", got, err)
	}
	if _, err := s.UpdateRunner(asBob, alice.org.ID, runner.ID, "stolen", nil, 1, false, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob's scope renamed alice's runner: %v", err)
	}
	if err := s.DeleteRunner(asBob, alice.org.ID, runner.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob's scope deleted alice's runner: %v", err)
	}
	if _, err := s.GetRun(asBob, alice.org.ID, run.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob's scope read alice's run: %v", err)
	}
	if got, err := s.ListRepositories(asBob, alice.org.ID); err != nil || len(got) != 0 {
		t.Errorf("bob's scope listed alice's repositories: %v, %v", got, err)
	}
	// A query with no organization in it at all.
	if got, err := s.ListRunLog(asBob, run.ID, 0, 10); err != nil || len(got) != 0 {
		t.Errorf("bob's scope read alice's run log: %v, %v", got, err)
	}
	if got, err := s.ListRunLog(asAlice, run.ID, 0, 10); err != nil || len(got) != 1 {
		t.Errorf("alice's scope cannot read her own run log: %v, %v", got, err)
	}
	// Writing a row for another organization is refused outright.
	if _, _, err := s.CreateRunner(asBob, alice.org.ID, "planted", nil, 1, false, nil, time.Hour); err == nil {
		t.Error("bob's scope created a runner in alice's organization")
	}

	// Straight SQL with no WHERE clause sees one organization's rows only.
	for _, table := range []string{"runners", "installations", "repositories", "runs", "run_log", "prompts", "prompt_versions"} {
		var mine, theirs, none int
		count := `SELECT count(*) FROM ` + table
		if err := s.pool.QueryRow(asAlice, count).Scan(&mine); err != nil {
			t.Fatalf("%s as alice: %v", table, err)
		}
		if err := s.pool.QueryRow(asBob, count+` WHERE true`).Scan(&theirs); err != nil {
			t.Fatalf("%s as bob: %v", table, err)
		}
		if err := s.pool.QueryRow(WithoutOrg(sys), count).Scan(&none); err != nil {
			t.Fatalf("%s without an organization: %v", table, err)
		}
		var all int
		if err := s.pool.QueryRow(sys, count).Scan(&all); err != nil {
			t.Fatal(err)
		}
		if mine == 0 || mine+theirs != all || none != 0 {
			t.Errorf("%s: alice sees %d, bob %d, no organization %d, of %d rows", table, mine, theirs, none, all)
		}
	}

	// A scope without an organization still serves what is not tenant data.
	if orgs, err := s.ListOrgs(WithoutOrg(sys), alice.user.ID); err != nil || len(orgs) != 1 {
		t.Errorf("organizations of a user, without a scope: %v, %v", orgs, err)
	}

	// The connection shared by the instance: readable by all, changed by none.
	id, err := s.NewID(sys)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := s.InsertConnection(sys, &Connection{ID: id, Kind: KindGitHub, Name: "shared",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "shared-app"})
	if err != nil {
		t.Fatal(err)
	}
	if conns, err := s.ListConnections(asBob, bob.org.ID); err != nil || len(conns) != 2 {
		t.Errorf("bob should see the shared connection and his own: %d, %v", len(conns), err)
	}
	shared.Name = "hijacked"
	if _, err := s.UpdateConnection(asBob, shared); !errors.Is(err, ErrNotFound) {
		t.Errorf("an organization's scope changed the shared connection: %v", err)
	}
	if err := s.DeleteConnection(asBob, shared.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("an organization's scope deleted the shared connection: %v", err)
	}
	id2, _ := s.NewID(sys)
	if _, err := s.InsertConnection(asBob, &Connection{ID: id2, Kind: "other", Name: "x", BaseURL: "b", APIURL: "a", ExternalID: "1"}); err == nil {
		t.Error("an organization's scope created a shared connection")
	}
	// Alice's own connection is invisible to bob even by ID, through a lookup
	// that has no tenant check of its own.
	aliceConns, _ := s.ListConnections(asAlice, alice.org.ID)
	for _, c := range aliceConns {
		if c.OrgID == nil {
			continue
		}
		if _, err := s.Connection(asBob, c.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("bob's scope read alice's connection by ID: %v", err)
		}
	}
}

func TestRowLevelSecurity(t *testing.T) {
	isolation(t, testStore(t))
}

func TestScopeIsRequired(t *testing.T) {
	s := testStore(t)
	if _, err := s.ListOrgs(context.Background(), "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrNoScope) {
		t.Errorf("a query without a scope: %v, want ErrNoScope", err)
	}
	if err := s.pool.QueryRow(WithOrg(context.Background(), ""), `SELECT 1`).Scan(new(int)); err == nil {
		t.Error("an empty organization ID was accepted as a scope")
	}
}

// A connection carries its scope from one use to the next, so each use must
// set it again. One connection, every scope in turn.
func TestScopeDoesNotLeakBetweenUsesOfAConnection(t *testing.T) {
	s := testStore(t)
	sys := AsSystem(context.Background())
	alice, bob := newFixture(t, s, "alice"), newFixture(t, s, "bob")
	count := func(ctx context.Context) int {
		t.Helper()
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM repositories`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for i := 0; i < 5; i++ {
		if got := count(sys); got != 2 {
			t.Fatalf("system scope sees %d repositories, want 2", got)
		}
		if got := count(WithOrg(sys, alice.org.ID)); got != 1 {
			t.Fatalf("after a system query, alice sees %d repositories", got)
		}
		if got := count(WithoutOrg(sys)); got != 0 {
			t.Fatalf("after alice, no organization sees %d repositories", got)
		}
		if got := count(WithOrg(sys, bob.org.ID)); got != 1 {
			t.Fatalf("bob sees %d repositories", got)
		}
	}
}

// On a managed Postgres the server's user is not a superuser. It owns the
// tables, and owners are exempt from policies just as superusers are, so the
// switch to the tenant role has to work there too.
func TestRowLevelSecurityWithOrdinaryOwner(t *testing.T) {
	testStore(t) // skips without a server, and makes sure the tenant role exists
	admin := os.Getenv("REAGENT_TEST_DATABASE_URL")
	ctx := context.Background()
	name := fmt.Sprintf("reagent_owner_%d", time.Now().UnixNano())

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for _, stmt := range []string{
		`CREATE ROLE ` + name + ` LOGIN PASSWORD 'test' NOSUPERUSER NOCREATEROLE`,
		// What an administrator does when the server's user may not create roles.
		`GRANT ` + TenantRole + ` TO ` + name,
		`CREATE DATABASE ` + name + ` OWNER ` + name,
	} {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", strings.SplitN(stmt, " ", 3)[0], err)
		}
	}
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.User, u.Path = url.UserPassword(name, "test"), "/"+name
	s, err := Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		if c, err := pgx.Connect(ctx, admin); err == nil {
			_, _ = c.Exec(ctx, `DROP DATABASE `+name+` WITH (FORCE)`)
			_, _ = c.Exec(ctx, `DROP ROLE `+name)
			c.Close(ctx)
		}
	})
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate as an ordinary user: %v", err)
	}
	isolation(t, s)
}
