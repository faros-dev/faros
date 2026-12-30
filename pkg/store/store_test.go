package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// testStore returns a Store on a fresh, migrated database. The tests need a
// real Postgres: run them with `make test-db`, or set
// FAROS_TEST_DATABASE_URL to a server where databases can be created.
func testStore(t *testing.T) *Store {
	t.Helper()
	admin := os.Getenv("FAROS_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("FAROS_TEST_DATABASE_URL is not set; run `make test-db`")
	}
	ctx := AsSystem(context.Background())
	name := fmt.Sprintf("faros_test_%d", time.Now().UnixNano())
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connect to test server: %v", err)
	}
	if _, err := conn.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	conn.Close(ctx)

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	s, err := Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		if conn, err := pgx.Connect(ctx, admin); err == nil {
			_, _ = conn.Exec(ctx, `DROP DATABASE `+name+` WITH (FORCE)`)
			conn.Close(ctx)
		}
	})
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return s
}

func signIn(t *testing.T, s *Store, login string) (*User, *Org) {
	t.Helper()
	ctx := AsSystem(context.Background())
	u, err := s.SignIn(ctx, SignInParams{Provider: ProviderDev, Subject: login, Login: login, Name: login})
	if err != nil {
		t.Fatalf("sign in %s: %v", login, err)
	}
	orgs, err := s.ListOrgs(ctx, u.ID)
	if err != nil || len(orgs) == 0 {
		t.Fatalf("orgs of %s: %v, %v", login, orgs, err)
	}
	return u, orgs[0]
}

func TestMigrateIsRepeatable(t *testing.T) {
	s := testStore(t)
	// A second replica starting, or a restart, runs Migrate again.
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var n int
	if err := s.pool.QueryRow(AsSystem(context.Background()), `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	files, _ := migrations.ReadDir("migrations")
	if n != len(files) {
		t.Errorf("%d migrations recorded, %d files embedded", n, len(files))
	}
}

// Two migrations must never share a number: which one runs first would then
// depend on the rest of the file name, and a rename changes what is applied.
func TestMigrationNumbersAreUnique(t *testing.T) {
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, f := range files {
		number, _, ok := strings.Cut(f.Name(), "_")
		if !ok {
			t.Errorf("migration %s has no number prefix", f.Name())
			continue
		}
		if other, dup := seen[number]; dup {
			t.Errorf("migrations %s and %s share the number %s", other, f.Name(), number)
		}
		seen[number] = f.Name()
	}
}

func TestSignIn(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())

	alice, aliceOrg := signIn(t, s, "alice")
	if !alice.InstanceAdmin {
		t.Error("the first user of an instance should be instance admin")
	}
	if !aliceOrg.Personal || aliceOrg.Role != RoleOwner || aliceOrg.Slug != "alice" {
		t.Errorf("personal org = %+v", aliceOrg)
	}
	bob, _ := signIn(t, s, "bob")
	if bob.InstanceAdmin {
		t.Error("the second user must not be instance admin")
	}

	// The same identity signs in again: same user, no second org.
	again, _ := signIn(t, s, "alice")
	if again.ID != alice.ID {
		t.Error("signing in twice created a second user")
	}
	if orgs, _ := s.ListOrgs(ctx, alice.ID); len(orgs) != 1 {
		t.Errorf("alice has %d orgs after signing in twice", len(orgs))
	}

	// A different provider knows someone else by the same name. They must
	// become a different user, not take over the existing account.
	other, err := s.SignIn(ctx, SignInParams{Provider: "github", Subject: "42", Login: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if other.ID == alice.ID {
		t.Fatal("a different identity with the same login was merged into an existing user")
	}
	if other.Login == "alice" {
		t.Errorf("login collision was not resolved: %q", other.Login)
	}

	// Logins are unique without regard to case, as GitHub's are: a name in
	// another case is a collision too. The identity keeps the name the
	// provider uses, which is what the collision took away.
	shouty, err := s.SignIn(ctx, SignInParams{Provider: "oidc", Subject: "u-1", Login: "ALICE"})
	if err != nil {
		t.Fatal(err)
	}
	if shouty.ID == alice.ID || strings.EqualFold(shouty.Login, "alice") {
		t.Errorf("an account named ALICE got login %q", shouty.Login)
	}
	if ids, err := s.Identities(ctx, shouty.ID); err != nil || !reflect.DeepEqual(ids, []Identity{{Provider: "oidc", Subject: "u-1", Login: "ALICE"}}) {
		t.Errorf("identities = %+v, %v", ids, err)
	}
	if u, err := s.UserByLogin(ctx, "ALICE"); err != nil || u.ID != alice.ID {
		t.Errorf("UserByLogin(ALICE) = %v, %v; want alice", u, err)
	}
	// A rename at the provider is followed, in the identity always and in the
	// login unless the new name is held, in any case, by somebody else.
	renamed, err := s.SignIn(ctx, SignInParams{Provider: "oidc", Subject: "u-1", Login: "Bob"})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Login != shouty.Login {
		t.Errorf("a rename into bob's name changed the login to %q", renamed.Login)
	}
	if ids, err := s.Identities(ctx, shouty.ID); err != nil || len(ids) != 1 || ids[0].Login != "Bob" {
		t.Errorf("identities after a rename = %+v, %v", ids, err)
	}
	renamed, err = s.SignIn(ctx, SignInParams{Provider: "oidc", Subject: "u-1", Login: "Dave"})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Login != "Dave" {
		t.Errorf("a rename into a free name left the login %q", renamed.Login)
	}
}

func TestTenantIsolation(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	alice, aliceOrg := signIn(t, s, "alice")
	bob, bobOrg := signIn(t, s, "bob")

	if _, err := s.OrgForUser(ctx, aliceOrg.Slug, bob.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob can load alice's org: %v", err)
	}
	r, _, err := s.CreateRunner(ctx, aliceOrg.ID, "laptop", nil, 1, false, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRunner(ctx, bobOrg.ID, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("alice's runner is readable through bob's org: %v", err)
	}
	if err := s.DeleteRunner(ctx, bobOrg.ID, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("alice's runner is deletable through bob's org: %v", err)
	}
	p, err := s.CreatePrompt(ctx, aliceOrg.ID, "p", "text", alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPrompt(ctx, bobOrg.ID, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("alice's prompt is readable through bob's org: %v", err)
	}
	// A malformed ID is "not found", not an internal error.
	if _, err := s.GetRunner(ctx, aliceOrg.ID, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Errorf("malformed id: %v", err)
	}
}

func TestLastOwnerIsProtected(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	alice, _ := signIn(t, s, "alice")
	bob, _ := signIn(t, s, "bob")
	org, err := s.CreateOrg(ctx, "acme", "Acme", alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateMemberRole(ctx, org.ID, alice.ID, RoleMember); !errors.Is(err, ErrLastOwner) {
		t.Errorf("demoting the only owner: %v", err)
	}
	if err := s.RemoveMember(ctx, org.ID, alice.ID); !errors.Is(err, ErrLastOwner) {
		t.Errorf("removing the only owner: %v", err)
	}
	if _, err := s.AddMember(ctx, org.ID, bob.ID, RoleOwner); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveMember(ctx, org.ID, alice.ID); err != nil {
		t.Errorf("with a second owner, the first can leave: %v", err)
	}
}

func TestRunnerRegistrationTokenIsSingleUse(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	_, org := signIn(t, s, "alice")
	_, token, err := s.CreateRunner(ctx, org.ID, "laptop", nil, 1, false, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	r, slug, cred, err := s.RegisterRunner(ctx, token, "host", "v1")
	if err != nil || slug != org.Slug || cred == "" {
		t.Fatalf("register: %v", err)
	}
	if _, _, _, err := s.RegisterRunner(ctx, token, "host", "v1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the registration token worked twice: %v", err)
	}
	if got, err := s.RunnerByCredential(ctx, cred); err != nil || got.ID != r.ID {
		t.Errorf("credential lookup: %v", err)
	}
	if _, err := s.RunnerByCredential(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Error("the registration token is accepted as a credential")
	}

	// An expired token does not register.
	_, expired, err := s.CreateRunner(ctx, org.ID, "late", nil, 1, false, nil, -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.RegisterRunner(ctx, expired, "host", "v1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an expired registration token worked: %v", err)
	}
}

// fixture is an org with a connected repository.
type fixture struct {
	s    *Store
	org  *Org
	user *User
	repo *Repository
}

func newFixture(t *testing.T, s *Store, login string) *fixture {
	t.Helper()
	ctx := AsSystem(context.Background())
	user, org := signIn(t, s, login)
	id, err := s.NewID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := s.InsertConnection(ctx, &Connection{ID: id, OrgID: &org.ID, Kind: KindGitHub, Name: "app",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: login + "-app"})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := s.BindInstallation(ctx, conn.ID, org.ID, InstallationDetails{ExternalID: "1", AccountName: login})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SyncRepositories(ctx, inst, []RepositoryDetails{{ExternalID: "10", FullName: login + "/repo"}}, true); err != nil {
		t.Fatal(err)
	}
	repos, err := s.ListRepositories(ctx, org.ID)
	if err != nil || len(repos) != 1 {
		t.Fatalf("repositories: %v %v", repos, err)
	}
	return &fixture{s: s, org: org, user: user, repo: repos[0]}
}

func (f *fixture) queue(t *testing.T, pr int32, sha, trigger string, labels ...string) (*Run, bool, []*Run) {
	t.Helper()
	run, created, superseded, err := f.s.QueueRun(AsSystem(context.Background()), NewRun{
		OrgID: f.org.ID, RepositoryID: f.repo.ID, PRNumber: pr, HeadSHA: sha, BaseSHA: "base",
		Trigger: trigger, Harness: "claude-code", Prompt: "p", RunnerLabels: labels,
	})
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	return run, created, superseded
}

// onlineRunner registers a runner and marks it connected with the given harness.
func (f *fixture) onlineRunner(t *testing.T, name string, maxParallel int32, labels ...string) *Runner {
	t.Helper()
	ctx := AsSystem(context.Background())
	_, token, err := f.s.CreateRunner(ctx, f.org.ID, name, labels, maxParallel, false, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, err := f.s.RegisterRunner(ctx, token, "host", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.RunnerSeen(ctx, r.ID, "host", "v1", []string{"claude-code"}); err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *fixture) status(t *testing.T, id string) (string, string) {
	t.Helper()
	run, err := f.s.GetRun(AsSystem(context.Background()), f.org.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return run.Status, run.StatusDetail
}

func TestQueueRunKeepsOneReviewPerPullRequest(t *testing.T) {
	s := testStore(t)
	f := newFixture(t, s, "alice")

	first, created, _ := f.queue(t, 7, "sha1", TriggerWebhook)
	if !created {
		t.Fatal("first run not created")
	}
	// GitHub sends "opened" and "synchronize" close together for one commit.
	dup, created, _ := f.queue(t, 7, "sha1", TriggerWebhook)
	if created || dup.ID != first.ID {
		t.Error("a second webhook for the same commit queued a second review")
	}
	// A person asking again does get a new run, replacing the old one.
	manual, created, superseded := f.queue(t, 7, "sha1", TriggerManual)
	if !created || len(superseded) != 1 || superseded[0].ID != first.ID {
		t.Errorf("manual rerun: created=%v superseded=%v", created, superseded)
	}
	// A new commit replaces what is active.
	second, created, superseded := f.queue(t, 7, "sha2", TriggerWebhook)
	if !created || len(superseded) != 1 || superseded[0].ID != manual.ID {
		t.Errorf("new commit: created=%v superseded=%d", created, len(superseded))
	}
	if st, _ := f.status(t, manual.ID); st != RunSuperseded {
		t.Errorf("replaced run is %s", st)
	}
	// Another pull request is unaffected.
	if _, created, superseded := f.queue(t, 8, "sha9", TriggerWebhook); !created || len(superseded) != 0 {
		t.Error("a run for another pull request interfered")
	}
	if st, _ := f.status(t, second.ID); st != RunQueued {
		t.Errorf("second run is %s", st)
	}
}

func TestClaimRun(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	other := newFixture(t, s, "bob")

	run1, _, _ := f.queue(t, 1, "a", TriggerWebhook)
	run2, _, _ := f.queue(t, 2, "b", TriggerWebhook)

	claim := func(ids ...string) *Run {
		t.Helper()
		r, err := s.ClaimRun(ctx, ids)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		return r
	}

	// Nothing connected.
	if r := claim(); r != nil {
		t.Fatal("claimed without any runner")
	}
	if _, detail := f.status(t, run1.ID); detail != "no runner online" {
		t.Errorf("queue reason = %q", detail)
	}

	// Another org's runner must never take this org's run.
	foreign := other.onlineRunner(t, "bobs", 4)
	if r := claim(foreign.ID); r != nil {
		t.Fatalf("org %s's run was handed to another org's runner", f.org.Slug)
	}

	// A runner that exists but whose tunnel this server does not hold.
	mine := f.onlineRunner(t, "laptop", 1)
	if r := claim(foreign.ID); r != nil {
		t.Fatal("claimed for a runner that is not connected here")
	}

	// Oldest first, one at a time on a single-threaded runner.
	got := claim(mine.ID, foreign.ID)
	if got == nil || got.ID != run1.ID || got.RunnerName != "laptop" || got.Status != RunRunning || got.Attempts != 1 {
		t.Fatalf("first claim = %+v", got)
	}
	if r := claim(mine.ID); r != nil {
		t.Fatal("a single-threaded runner was given a second run")
	}
	if _, detail := f.status(t, run2.ID); detail != "all runners are busy" {
		t.Errorf("queue reason = %q", detail)
	}

	// Finishing the first frees the slot.
	if ok, err := s.FinishRun(ctx, run1.ID, RunSucceeded, "", "fine", "https://review", []FindingRow{
		{Path: "a.go", StartLine: 1, EndLine: 1, Severity: "error", Body: "x", Inline: true},
	}); err != nil || !ok {
		t.Fatalf("finish: %v %v", ok, err)
	}
	if got := claim(mine.ID); got == nil || got.ID != run2.ID {
		t.Fatalf("second claim = %+v", got)
	}
	done, _ := s.GetRun(ctx, f.org.ID, run1.ID)
	if done.FindingCount != 1 || done.ReviewURL == "" || done.FinishedAt == nil {
		t.Errorf("finished run = %+v", done)
	}
}

// A run started for particular runners waits for them, even when another
// runner is free, and says which ones it waits for.
func TestClaimRunHonoursPickedRunners(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	other := f.onlineRunner(t, "other", 8)
	wanted := f.onlineRunner(t, "wanted", 1)

	queue := func(pr int32) *Run {
		t.Helper()
		run, _, _, err := s.QueueRun(ctx, NewRun{
			OrgID: f.org.ID, RepositoryID: f.repo.ID, PRNumber: pr, HeadSHA: "a", BaseSHA: "base",
			Trigger: TriggerManual, Harness: "claude-code", Prompt: "p",
			PickedRunnerIDs: []string{wanted.ID}, PickedRunnerNames: []string{"wanted"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	first := queue(1)
	if got, _ := s.GetRun(ctx, f.org.ID, first.ID); len(got.PickedRunnerIDs) != 1 || got.PickedRunnerIDs[0] != wanted.ID || got.PickedRunnerNames[0] != "wanted" {
		t.Fatalf("picked runners read back as %v %v", got.PickedRunnerIDs, got.PickedRunnerNames)
	}
	if r, _ := s.ClaimRun(ctx, []string{other.ID}); r != nil {
		t.Fatal("a run picked for one runner went to another")
	}
	if _, detail := f.status(t, first.ID); detail != "none of the runners picked for this run is online: wanted" {
		t.Errorf("queue reason = %q", detail)
	}
	if r, _ := s.ClaimRun(ctx, []string{other.ID, wanted.ID}); r == nil || r.RunnerName != "wanted" {
		t.Fatalf("claim = %+v", r)
	}
	// The picked runner takes one run at a time; the next one waits for it
	// instead of moving to the free runner.
	second := queue(2)
	if r, _ := s.ClaimRun(ctx, []string{other.ID, wanted.ID}); r != nil {
		t.Fatal("a run picked for a busy runner went to another")
	}
	if _, detail := f.status(t, second.ID); detail != "the runners picked for this run are busy" {
		t.Errorf("queue reason = %q", detail)
	}
}

func TestClaimRunHonoursLabelsAndOrgLimit(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	plain := f.onlineRunner(t, "plain", 8)

	gpu, _, _ := f.queue(t, 1, "a", TriggerWebhook, "gpu")
	if r, _ := s.ClaimRun(ctx, []string{plain.ID}); r != nil {
		t.Fatal("a run that needs the label gpu went to a runner without it")
	}
	if _, detail := f.status(t, gpu.ID); detail != "no online runner has the labels gpu" {
		t.Errorf("queue reason = %q", detail)
	}
	labelled := f.onlineRunner(t, "big", 8, "gpu", "linux")
	if r, _ := s.ClaimRun(ctx, []string{plain.ID, labelled.ID}); r == nil || r.RunnerName != "big" {
		t.Fatalf("labelled claim = %+v", r)
	}

	// The org allows two at once (the default); a third waits even though
	// the runners have room.
	f.queue(t, 2, "b", TriggerWebhook)
	third, _, _ := f.queue(t, 3, "c", TriggerWebhook)
	if r, _ := s.ClaimRun(ctx, []string{plain.ID, labelled.ID}); r == nil {
		t.Fatal("second run not claimed")
	}
	if r, _ := s.ClaimRun(ctx, []string{plain.ID, labelled.ID}); r != nil {
		t.Fatal("the org concurrency limit was exceeded")
	}
	if _, detail := f.status(t, third.ID); detail != "organization concurrency limit reached" {
		t.Errorf("queue reason = %q", detail)
	}
}

func TestRunLifecycle(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	runner := f.onlineRunner(t, "laptop", 4)

	// Cancelled while running: the late result must not overwrite it.
	run, _, _ := f.queue(t, 1, "a", TriggerWebhook)
	if r, _ := s.ClaimRun(ctx, []string{runner.ID}); r == nil {
		t.Fatal("not claimed")
	}
	if _, err := s.CancelRun(ctx, f.org.ID, run.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FinishRun(ctx, run.ID, RunSucceeded, "", "s", "u", nil); err != nil || ok {
		t.Errorf("a cancelled run accepted a result: ok=%v err=%v", ok, err)
	}
	if st, _ := f.status(t, run.ID); st != RunCancelled {
		t.Errorf("status = %s", st)
	}
	if _, err := s.CancelRun(ctx, f.org.ID, run.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("cancelling twice: %v", err)
	}

	// A runner that keeps disconnecting: requeued, then failed for good.
	flaky, _, _ := f.queue(t, 2, "b", TriggerWebhook)
	for attempt := 1; attempt <= MaxRunAttempts; attempt++ {
		if r, _ := s.ClaimRun(ctx, []string{runner.ID}); r == nil || r.ID != flaky.ID {
			t.Fatalf("attempt %d not claimed", attempt)
		}
		st, err := s.RequeueRun(ctx, flaky.ID, "the runner disconnected")
		if err != nil {
			t.Fatal(err)
		}
		want := RunQueued
		if attempt == MaxRunAttempts {
			want = RunFailed
		}
		if st != want {
			t.Fatalf("after attempt %d status = %s, want %s", attempt, st, want)
		}
	}

	// The log is ordered and readable in pages.
	for _, line := range []string{"one", "two", "three"} {
		if err := s.AppendRunLog(ctx, flaky.ID, "log", line); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := s.ListRunLog(ctx, flaky.ID, 1, 10)
	if err != nil || len(entries) != 2 || entries[0].Text != "two" || entries[1].Seq != 3 {
		t.Errorf("log after seq 1 = %+v, %v", entries, err)
	}
}

func TestExpireQueuedRuns(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	old, _, _ := f.queue(t, 1, "a", TriggerWebhook)
	fresh, _, _ := f.queue(t, 2, "b", TriggerWebhook)
	// The org's timeout is a day; age one run past it.
	if _, err := s.pool.Exec(ctx, `UPDATE runs SET created_at = now() - interval '25 hours' WHERE id=$1`, old.ID); err != nil {
		t.Fatal(err)
	}
	expired, err := s.ExpireQueuedRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired[0].ID != old.ID || expired[0].Status != RunFailed {
		t.Fatalf("expired = %+v", expired)
	}
	if !strings.Contains(expired[0].StatusDetail, "gave up after waiting") {
		t.Errorf("detail = %q", expired[0].StatusDetail)
	}
	if st, _ := f.status(t, fresh.ID); st != RunQueued {
		t.Errorf("a fresh run was expired: %s", st)
	}
}

func TestInstallationBelongsToOneOrg(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	_, bobOrg := signIn(t, s, "bob")
	conns, err := s.ListConnections(ctx, f.org.ID)
	if err != nil || len(conns) != 1 {
		t.Fatal(err)
	}
	// The same installation cannot be claimed by a second org.
	if _, err := s.BindInstallation(ctx, conns[0].ID, bobOrg.ID, InstallationDetails{ExternalID: "1"}); !errors.Is(err, ErrConflict) {
		t.Errorf("binding another org's installation: %v", err)
	}
	// The owning org refreshing it is fine.
	if _, err := s.BindInstallation(ctx, conns[0].ID, f.org.ID, InstallationDetails{ExternalID: "1", AccountName: "renamed"}); err != nil {
		t.Errorf("refresh by the owner: %v", err)
	}
}

func TestUpdateRunner(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	_, org := signIn(t, s, "alice")
	_, other := signIn(t, s, "bob")
	r, _, err := s.CreateRunner(ctx, org.ID, "laptop", []string{"linux"}, 1, false, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateRunner(ctx, org.ID, "desktop", nil, 1, false, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdateRunner(ctx, org.ID, r.ID, "workstation", []string{"gpu", "linux"}, 4, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "workstation" || got.MaxParallel != 4 || strings.Join(got.Labels, ",") != "gpu,linux" || !got.DeepDive {
		t.Errorf("updated runner = %+v", got)
	}
	// Clearing labels stores an empty list, not NULL.
	if got, err = s.UpdateRunner(ctx, org.ID, r.ID, "workstation", nil, 4, false, nil); err != nil || got.Labels == nil || len(got.Labels) != 0 {
		t.Errorf("clearing labels: %+v, %v", got, err)
	}
	if _, err := s.UpdateRunner(ctx, org.ID, r.ID, "desktop", nil, 1, false, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("taking another runner's name: %v", err)
	}
	if _, err := s.UpdateRunner(ctx, other.ID, r.ID, "stolen", nil, 1, false, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("updating through another org: %v", err)
	}
	// A credential set on the runner is counted on the credential, and can be
	// cleared again.
	cid, _ := s.NewID(ctx)
	if _, err := s.InsertModelCredential(ctx, &ModelCredential{ID: cid, OrgID: org.ID, Name: "team", Kind: ModelKindAnthropic,
		AuthScheme: AuthAPIKey, EncSecret: []byte("sealed"), SecretHint: "hint"}); err != nil {
		t.Fatal(err)
	}
	if got, err = s.UpdateRunner(ctx, org.ID, r.ID, "workstation", nil, 4, false, &cid); err != nil || got.ModelCredentialID == nil || *got.ModelCredentialID != cid {
		t.Fatalf("setting a credential: %+v, %v", got, err)
	}
	if c, err := s.GetModelCredential(ctx, org.ID, cid); err != nil || c.RunnerCount != 1 {
		t.Errorf("credential's runner count: %+v, %v", c, err)
	}
	if got, err = s.UpdateRunner(ctx, org.ID, r.ID, "workstation", nil, 4, false, nil); err != nil || got.ModelCredentialID != nil {
		t.Errorf("clearing the credential: %+v, %v", got, err)
	}
}

func TestUpdateConnection(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	conns, err := s.ListConnections(ctx, f.org.ID)
	if err != nil || len(conns) != 1 {
		t.Fatal(err)
	}
	c := conns[0]
	identity := c.Kind + c.BaseURL + c.ExternalID
	c.Name, c.Slug, c.ClientID = "Renamed", "renamed", "Iv1.new"
	c.EncPrivateKey, c.EncWebhookSecret, c.WebhooksActive = []byte("k2"), []byte("w2"), true
	// Not updatable: which app this is.
	c.ExternalID, c.BaseURL = "999", "https://elsewhere.example.com"
	got, err := s.UpdateConnection(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Renamed" || got.Slug != "renamed" || got.ClientID != "Iv1.new" ||
		string(got.EncPrivateKey) != "k2" || string(got.EncWebhookSecret) != "w2" || !got.WebhooksActive {
		t.Errorf("updated connection = %+v", got)
	}
	if got.Kind+got.BaseURL+got.ExternalID != identity {
		t.Errorf("the connection's identity changed to %s %s %s", got.Kind, got.BaseURL, got.ExternalID)
	}
}

func TestSyncRepositoriesKeepsChoices(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	insts, _ := s.ListInstallations(ctx, f.org.ID)
	inst := insts[0]

	// An app's repository is reviewed without being asked until that is
	// turned off, and a sync leaves the choice alone.
	if !f.repo.AutoReview {
		t.Error("automatic reviews are off for a new repository of an app")
	}
	if got, err := s.SetRepositoryAutoReview(ctx, f.org.ID, f.repo.ID, false); err != nil || got.AutoReview || !got.Enabled {
		t.Fatalf("turning automatic reviews off = %+v, %v", got, err)
	}

	if _, err := s.SetRepositoryEnabled(ctx, f.org.ID, f.repo.ID, false); err != nil {
		t.Fatal(err)
	}
	// A sync that still lists the repository must not turn reviews back on,
	// a new repository gets the default, and one no longer covered goes away.
	err := s.SyncRepositories(ctx, inst, []RepositoryDetails{
		{ExternalID: "10", FullName: "alice/renamed"},
		{ExternalID: "11", FullName: "alice/new"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	repos, _ := s.ListRepositories(ctx, f.org.ID)
	got := map[string]bool{}
	for _, r := range repos {
		got[r.FullName] = r.Enabled
	}
	if len(got) != 2 || got["alice/renamed"] != false || got["alice/new"] != true {
		t.Errorf("after sync: %v", got)
	}
	if kept, err := s.GetRepository(ctx, f.org.ID, f.repo.ID); err != nil || kept.AutoReview {
		t.Errorf("after a sync, automatic reviews = %+v, %v", kept, err)
	}
	if err := s.SyncRepositories(ctx, inst, nil, true); err != nil {
		t.Fatal(err)
	}
	if repos, _ := s.ListRepositories(ctx, f.org.ID); len(repos) != 0 {
		t.Errorf("%d repositories left after the installation lost access to all", len(repos))
	}
}

func TestRulesOrderAndReferences(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	alice, org := signIn(t, s, "alice")
	_, bobOrg := signIn(t, s, "bob")

	prompt, err := s.CreatePrompt(ctx, org.ID, "p", "v1 text", alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Saving the same text is not a new version; new text is.
	if p, _ := s.UpdatePrompt(ctx, org.ID, prompt.ID, "p", "v1 text", alice.ID); p.Version != 1 {
		t.Errorf("unchanged text bumped the version to %d", p.Version)
	}
	if p, _ := s.UpdatePrompt(ctx, org.ID, prompt.ID, "p", "v2 text", alice.ID); p.Version != 2 {
		t.Errorf("changed text gave version %d", p.Version)
	}

	foreignSkill, err := s.CreateSkill(ctx, bobOrg.ID, "theirs", "", []SkillFile{{Path: "SKILL.md", Content: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateRule(ctx, &Rule{OrgID: org.ID, Name: "a", Enabled: true, PromptID: &prompt.ID, SkillIDs: []string{foreignSkill.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.SkillIDs) != 0 {
		t.Error("a rule attached another org's skill")
	}
	b, _ := s.CreateRule(ctx, &Rule{OrgID: org.ID, Name: "b", Enabled: true})
	c, _ := s.CreateRule(ctx, &Rule{OrgID: org.ID, Name: "c", Enabled: true})

	order := func() string {
		rules, _ := s.ListRules(ctx, org.ID)
		var names []string
		for _, r := range rules {
			names = append(names, r.Name)
		}
		return strings.Join(names, "")
	}
	if order() != "abc" {
		t.Fatalf("initial order %s", order())
	}
	if err := s.ReorderRules(ctx, org.ID, []string{c.ID, a.ID, b.ID}); err != nil || order() != "cab" {
		t.Errorf("reorder: %v, order %s", err, order())
	}
	for name, ids := range map[string][]string{
		"missing one": {c.ID, a.ID},
		"duplicate":   {c.ID, c.ID, a.ID},
		"foreign id":  {c.ID, a.ID, foreignSkill.ID},
	} {
		if err := s.ReorderRules(ctx, org.ID, ids); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if order() != "cab" {
		t.Errorf("a rejected reorder changed the order to %s", order())
	}

	// Deleting the prompt leaves the rule in place on the built-in instructions.
	if err := s.DeletePrompt(ctx, org.ID, prompt.ID); err != nil {
		t.Fatal(err)
	}
	rules, _ := s.ListRules(ctx, org.ID)
	for _, r := range rules {
		if r.PromptID != nil {
			t.Errorf("rule %s still points at the deleted prompt", r.Name)
		}
	}
}

func TestModelCredentialAuthSchemes(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	_, org := signIn(t, s, "alice")
	for _, scheme := range []string{AuthAPIKey, AuthBearer, AuthOAuthToken, "basic"} {
		id, _ := s.NewID(ctx)
		_, err := s.InsertModelCredential(ctx, &ModelCredential{ID: id, OrgID: org.ID, Name: scheme, Kind: ModelKindAnthropic,
			AuthScheme: scheme, EncSecret: []byte("sealed"), SecretHint: "hint"})
		if (err == nil) != (scheme != "basic") {
			t.Errorf("storing a credential with scheme %q: %v", scheme, err)
		}
	}
}

func TestModelCredentialDefault(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	_, org := signIn(t, s, "alice")
	add := func(name string, def bool) *ModelCredential {
		t.Helper()
		id, _ := s.NewID(ctx)
		c, err := s.InsertModelCredential(ctx, &ModelCredential{ID: id, OrgID: org.ID, Name: name, Kind: ModelKindAnthropic,
			AuthScheme: AuthAPIKey, EncSecret: []byte("sealed-" + name), SecretHint: "hint", IsDefault: def})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	one := add("one", true)
	two := add("two", true)
	def, err := s.DefaultModelCredential(ctx, org.ID)
	if err != nil || def.ID != two.ID {
		t.Fatalf("default = %+v, %v", def, err)
	}

	// Updating without a secret keeps the stored one.
	updated, err := s.UpdateModelCredential(ctx, &ModelCredential{ID: one.ID, OrgID: org.ID, Name: "one", AuthScheme: AuthBearer, IsDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(updated.EncSecret) != "sealed-one" || updated.SecretHint != "hint" || updated.AuthScheme != AuthBearer {
		t.Errorf("update without secret = %+v", updated)
	}
	if def, _ := s.DefaultModelCredential(ctx, org.ID); def.ID != one.ID {
		t.Error("making one the default did not replace the other")
	}
	rotated, _ := s.UpdateModelCredential(ctx, &ModelCredential{ID: one.ID, OrgID: org.ID, Name: "one", AuthScheme: AuthBearer,
		EncSecret: []byte("sealed-new"), SecretHint: "new"})
	if string(rotated.EncSecret) != "sealed-new" || rotated.SecretHint != "new" || rotated.IsDefault {
		t.Errorf("rotate = %+v", rotated)
	}
	if _, err := s.DefaultModelCredential(ctx, org.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("an org with no default: %v", err)
	}
}

func TestDeleteOrg(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	if _, _, err := s.DeleteOrg(ctx, f.org.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("deleting a personal org: %v", err)
	}
	org, err := s.CreateOrg(ctx, "acme", "Acme", f.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, _, _ := s.CreateRunner(ctx, org.ID, "r", nil, 1, false, nil, time.Hour)
	runners, runs, err := s.DeleteOrg(ctx, org.ID)
	if err != nil || len(runners) != 1 || runners[0] != r.ID || len(runs) != 0 {
		t.Fatalf("delete: runners=%v runs=%v err=%v", runners, runs, err)
	}
	if _, err := s.OrgForUser(ctx, "acme", f.user.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the org is still there: %v", err)
	}
	// The user and their personal org are untouched.
	if orgs, _ := s.ListOrgs(ctx, f.user.ID); len(orgs) != 1 || !orgs[0].Personal {
		t.Errorf("orgs after delete = %+v", orgs)
	}
}

func TestManualRepositoriesAndPolling(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")

	id, err := s.NewID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := s.InsertConnection(ctx, &Connection{ID: id, OrgID: &f.org.ID, Kind: KindGitHubUser, Name: "bot",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "7", Slug: "bot",
		EncToken: []byte("sealed"), TriggerLogins: []string{"bot", "alice"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(conn.EncToken) != "sealed" || len(conn.TriggerLogins) != 2 {
		t.Errorf("stored connection = %+v", conn)
	}
	// An app's numeric ID and a user's can be the same number.
	if _, err := s.InsertConnection(ctx, &Connection{ID: mustID(t, s), OrgID: &f.org.ID, Kind: KindGitHub, Name: "app7",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "7"}); err != nil {
		t.Errorf("an app with the same external ID as a user: %v", err)
	}
	conn.TriggerLogins = nil
	if conn, err = s.UpdateConnection(ctx, conn); err != nil || conn.TriggerLogins == nil || len(conn.TriggerLogins) != 0 {
		t.Fatalf("clearing the logins: %+v, %v", conn, err)
	}

	inst, err := s.BindInstallation(ctx, conn.ID, f.org.ID, InstallationDetails{ExternalID: "7", AccountName: "bot", AccountType: "User"})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := s.ImportRepository(ctx, inst, RepositoryDetails{ExternalID: "500", FullName: "upstream/project"})
	if err != nil {
		t.Fatal(err)
	}
	if !repo.Enabled || !repo.Manual() || repo.PolledAt != nil {
		t.Errorf("imported repository = %+v", repo)
	}
	// Nothing reports a pull request of a repository added by hand, so it is
	// never reviewed without being asked, whatever is stored.
	if repo.AutoReview {
		t.Error("a repository added by hand reports automatic reviews")
	}
	if got, err := s.SetRepositoryAutoReview(ctx, f.org.ID, repo.ID, true); err != nil || got.AutoReview {
		t.Errorf("automatic reviews on a repository added by hand = %+v, %v", got, err)
	}
	if f.repo.Manual() {
		t.Error("an app's repository reports as added by hand")
	}
	// Adding it again refreshes it and keeps the choice made since.
	if _, err := s.SetRepositoryEnabled(ctx, f.org.ID, repo.ID, false); err != nil {
		t.Fatal(err)
	}
	again, err := s.ImportRepository(ctx, inst, RepositoryDetails{ExternalID: "500", FullName: "upstream/renamed"})
	if err != nil || again.ID != repo.ID || again.FullName != "upstream/renamed" || again.Enabled {
		t.Errorf("second import = %+v, %v", again, err)
	}

	// Reviews are off: nothing to poll. The app's repository is never polled.
	if due, err := s.ClaimRepositoriesToPoll(ctx, 10); err != nil || len(due) != 0 {
		t.Fatalf("due with reviews off = %v, %v", due, err)
	}
	if _, err := s.SetRepositoryEnabled(ctx, f.org.ID, repo.ID, true); err != nil {
		t.Fatal(err)
	}
	due, err := s.ClaimRepositoriesToPoll(ctx, 10)
	if err != nil || len(due) != 1 || due[0].ID != repo.ID || due[0].OrgID != f.org.ID || due[0].ConnectionID != conn.ID || due[0].ETag != "" {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if time.Since(due[0].Cursor) > time.Minute {
		t.Errorf("polling starts at %s, want about now", due[0].Cursor)
	}
	// Claimed: not due again until the connection's interval has passed.
	claimable := func(polledSecondsAgo int) bool {
		t.Helper()
		if _, err := s.pool.Exec(ctx, `UPDATE repositories SET polled_at = now() - make_interval(secs => $2) WHERE id=$1`, repo.ID, polledSecondsAgo); err != nil {
			t.Fatal(err)
		}
		due, err := s.ClaimRepositoriesToPoll(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(due) == 1
	}
	if again, _ := s.ClaimRepositoriesToPoll(ctx, 10); len(again) != 0 {
		t.Errorf("claimed twice: %+v", again)
	}
	if conn.PollIntervalSeconds != DefaultPollIntervalSeconds || conn.EffectivePollSeconds() != 60 {
		t.Errorf("default interval = %d", conn.PollIntervalSeconds)
	}
	if claimable(55) || !claimable(65) {
		t.Error("the default interval is not a minute")
	}
	conn.PollIntervalSeconds = 300
	if conn, err = s.UpdateConnection(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if claimable(290) || !claimable(310) {
		t.Error("the connection's own interval is not followed")
	}

	cursor := due[0].Cursor.Add(5 * time.Second)
	if err := s.SetRepositoryPoll(ctx, RepositoryPoll{ID: repo.ID, Cursor: cursor, ETag: `"etag"`, ReviewETag: `"lines"`}, "GitHub could not be reached"); err != nil {
		t.Fatal(err)
	}
	if next, err := s.RepositoryPollState(ctx, repo.ID); err != nil || !next.Cursor.Equal(cursor) || next.ETag != `"etag"` || next.ReviewETag != `"lines"` {
		t.Errorf("after recording a poll: %+v, %v", next, err)
	}

	// Labels act from when they are set, and a poll under way does not undo that.
	long := time.Now().Add(-24 * time.Hour)
	if _, err := s.pool.Exec(ctx, `UPDATE repositories SET poll_event_cursor=$2, poll_event_etag='"events"' WHERE id=$1`, repo.ID, long); err != nil {
		t.Fatal(err)
	}
	setLabels := func(labels ...string) *RepositoryPoll {
		t.Helper()
		conn.TriggerLabels = labels
		if conn, err = s.UpdateConnection(ctx, conn); err != nil || len(conn.TriggerLabels) != len(labels) {
			t.Fatalf("setting labels: %+v, %v", conn, err)
		}
		next, err := s.RepositoryPollState(ctx, repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	first := setLabels("ai-review")
	if time.Since(first.EventCursor) > time.Minute || first.EventETag != "" {
		t.Errorf("after setting the first label: %+v", first)
	}
	stale := *first
	stale.EventCursor = long
	if err := s.SetRepositoryPoll(ctx, stale, "GitHub could not be reached"); err != nil {
		t.Fatal(err)
	}
	if same := setLabels("ai-review"); !same.EventCursor.Equal(first.EventCursor) {
		t.Errorf("the cursor moved to %s without a change, want %s", same.EventCursor, first.EventCursor)
	}
	if more := setLabels("ai-review", "second look"); !more.EventCursor.Equal(first.EventCursor.Add(time.Second)) {
		t.Errorf("another label starts at %s, want a second after %s", more.EventCursor, first.EventCursor)
	}

	// A rate limit doubles the interval and stops polling until it lifts.
	lifts := time.Now().Add(10 * time.Minute)
	limited, err := s.SlowConnectionPolling(ctx, conn.ID, &lifts, 3600)
	if err != nil || limited.PollIntervalSeconds != 300 || limited.PollBackoffSeconds != 600 || limited.EffectivePollSeconds() != 600 ||
		limited.PollLimitedAt == nil || limited.PollPausedUntil == nil {
		t.Fatalf("after a rate limit: %+v, %v", limited, err)
	}
	if claimable(100000) {
		t.Error("polled while GitHub said to wait")
	}
	// Other repositories running into the same limit do not double it again.
	if limited, _ = s.SlowConnectionPolling(ctx, conn.ID, nil, 3600); limited.PollBackoffSeconds != 600 || limited.PollPausedUntil == nil {
		t.Errorf("a second failure of the same limit: %+v", limited)
	}
	past := func(column string, ago time.Duration) {
		t.Helper()
		if _, err := s.pool.Exec(ctx, `UPDATE code_provider_connections SET `+column+` = $2 WHERE id=$1`, conn.ID, time.Now().Add(-ago)); err != nil {
			t.Fatal(err)
		}
	}
	past("poll_paused_until", time.Second)
	if claimable(590) || !claimable(610) {
		t.Error("the slowed-down interval is not followed once the limit lifts")
	}
	// Limited again later: slower still, but never slower than the cap.
	past("poll_limited_at", 11*time.Minute)
	if limited, _ = s.SlowConnectionPolling(ctx, conn.ID, nil, 3600); limited.PollBackoffSeconds != 1200 {
		t.Errorf("a later rate limit: backoff %d, want 1200", limited.PollBackoffSeconds)
	}
	past("poll_limited_at", 21*time.Minute)
	if limited, _ = s.SlowConnectionPolling(ctx, conn.ID, nil, 2000); limited.PollBackoffSeconds != 2000 {
		t.Errorf("at the cap: backoff %d, want 2000", limited.PollBackoffSeconds)
	}
	// A chosen interval above the cap is never shortened by it.
	limited.PollIntervalSeconds, limited.PollBackoffSeconds, limited.PollLimitedAt = 7200, 0, nil
	if _, err := s.UpdateConnection(ctx, limited); err != nil {
		t.Fatal(err)
	}
	if limited, _ = s.SlowConnectionPolling(ctx, conn.ID, nil, 3600); limited.EffectivePollSeconds() != 7200 {
		t.Errorf("above the cap: %d, want 7200", limited.EffectivePollSeconds())
	}
	t2, err := s.RepositoryTarget(ctx, f.org.ID, repo.ID)
	if err != nil || t2.Repository.PolledAt == nil || t2.Repository.PollError != "GitHub could not be reached" || t2.Connection.Kind != KindGitHubUser {
		t.Errorf("target = %+v, %v", t2, err)
	}

	// Another organization can neither see nor remove it.
	g := newFixture(t, s, "bob")
	if err := s.DeleteRepository(ctx, g.org.ID, repo.ID); err != ErrNotFound {
		t.Errorf("delete from another org: %v, want ErrNotFound", err)
	}
	if err := s.DeleteRepository(ctx, f.org.ID, repo.ID); err != nil {
		t.Fatal(err)
	}
	if repos, _ := s.ListRepositories(ctx, f.org.ID); len(repos) != 1 || repos[0].ID != f.repo.ID {
		t.Errorf("after delete: %+v", repos)
	}
}

func mustID(t *testing.T, s *Store) string {
	t.Helper()
	id, err := s.NewID(AsSystem(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFollowUpsAreQueuedApartFromReviews(t *testing.T) {
	s := testStore(t)
	f := newFixture(t, s, "alice")
	ctx := AsSystem(context.Background())
	followUp := func(pr int32, thread, reply int64) (*Run, []*Run) {
		t.Helper()
		run, created, superseded, err := s.QueueRun(ctx, NewRun{
			Kind: KindFollowUp, ThreadCommentID: thread, ReplyCommentID: reply,
			OrgID: f.org.ID, RepositoryID: f.repo.ID, PRNumber: pr, HeadSHA: "sha1", BaseSHA: "base",
			Trigger: TriggerComment, Harness: "claude-code", Prompt: "p",
		})
		if err != nil || !created {
			t.Fatalf("queue a follow-up: created=%v, %v", created, err)
		}
		return run, superseded
	}

	review, _, _ := f.queue(t, 7, "sha1", TriggerWebhook)
	if review.Kind != KindReview || review.ThreadCommentID != 0 {
		t.Errorf("a review is stored as %+v", review)
	}
	// A follow-up does not retire the review in flight, nor one in another
	// thread; it does retire an earlier one in its own thread.
	first, superseded := followUp(7, 100, 101)
	if len(superseded) != 0 || first.Kind != KindFollowUp || first.ThreadCommentID != 100 || first.ReplyCommentID != 101 {
		t.Errorf("first follow-up = %+v, superseded %d", first, len(superseded))
	}
	other, superseded := followUp(7, 200, 201)
	if len(superseded) != 0 {
		t.Error("a follow-up retired one in another thread")
	}
	second, superseded := followUp(7, 100, 102)
	if len(superseded) != 1 || superseded[0].ID != first.ID {
		t.Errorf("a newer reply in the thread superseded %d runs", len(superseded))
	}
	if st, detail := f.status(t, first.ID); st != RunSuperseded || !strings.Contains(detail, "newer reply") {
		t.Errorf("replaced follow-up is %s: %s", st, detail)
	}
	// A new commit replaces the review and leaves the follow-ups alone.
	if _, _, superseded := f.queue(t, 7, "sha2", TriggerWebhook); len(superseded) != 1 || superseded[0].ID != review.ID {
		t.Errorf("a new commit superseded %d runs", len(superseded))
	}
	for _, id := range []string{other.ID, second.ID} {
		if st, _ := f.status(t, id); st != RunQueued {
			t.Errorf("follow-up is %s after a new commit", st)
		}
	}
}

func TestReviewRun(t *testing.T) {
	s := testStore(t)
	f := newFixture(t, s, "alice")
	ctx := AsSystem(context.Background())
	runner := f.onlineRunner(t, "r1", 4)

	if ok, err := s.PullRequestReviewed(ctx, f.repo.ID, 7); err != nil || ok {
		t.Errorf("reviewed before any review: %v, %v", ok, err)
	}
	queued, _, _ := f.queue(t, 7, "sha1", TriggerWebhook)
	run, err := s.ClaimRun(ctx, []string{runner.ID})
	if err != nil || run == nil || run.ID != queued.ID {
		t.Fatalf("claim: %+v, %v", run, err)
	}
	if ok, err := s.FinishRun(ctx, run.ID, RunSucceeded, "", "fine", "https://github.invalid/alice/repo/pull/7#pullrequestreview-555", nil); err != nil || !ok {
		t.Fatalf("finish: %v, %v", ok, err)
	}
	if ok, err := s.PullRequestReviewed(ctx, f.repo.ID, 7); err != nil || !ok {
		t.Errorf("reviewed after a review: %v, %v", ok, err)
	}
	if ok, _ := s.PullRequestReviewed(ctx, f.repo.ID, 8); ok {
		t.Error("another pull request counts as reviewed")
	}
	if got, err := s.ReviewRun(ctx, f.repo.ID, 7, 555); err != nil || got.ID != run.ID {
		t.Errorf("ReviewRun = %+v, %v", got, err)
	}
	// The whole ID has to match, on the same pull request.
	for _, tc := range []struct {
		pr int32
		id int64
	}{{7, 55}, {7, 5}, {7, 1555}, {7, 0}, {8, 555}} {
		if _, err := s.ReviewRun(ctx, f.repo.ID, tc.pr, tc.id); err != ErrNotFound {
			t.Errorf("ReviewRun(#%d, %d): %v, want ErrNotFound", tc.pr, tc.id, err)
		}
	}
}

func TestOwnedPullRequests(t *testing.T) {
	s := testStore(t)
	f := newFixture(t, s, "alice")
	ctx := AsSystem(context.Background())
	o, err := s.InsertOwnedPullRequest(ctx, &OwnedPullRequest{
		OrgID: f.org.ID, RepositoryID: f.repo.ID, Number: 20, Title: "Fix", URL: "https://github.invalid/pr/20",
		Branch: "faros/pr-9-abc", BaseRef: "feature", HeadSHA: "c1", SourcePRNumber: 9, RequestedBy: "@alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	if o.State != OwnedOpen || o.Phase != PhaseChecking || o.MaxAttempts != 5 || o.Repository != "alice/repo" || o.FeedbackAt != nil {
		t.Errorf("inserted = %+v", o)
	}
	if got, err := s.OwnedPullRequestByNumber(ctx, f.repo.ID, 20); err != nil || got.ID != o.ID {
		t.Errorf("by number: %+v, %v", got, err)
	}
	if _, err := s.OwnedPullRequestByNumber(ctx, f.repo.ID, 21); err != ErrNotFound {
		t.Errorf("another number: %v", err)
	}
	claim := func() int {
		t.Helper()
		due, err := s.ClaimOwnedPullRequests(ctx, 30*time.Second, 5*time.Minute, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(due)
	}
	// Never looked at: due. Looked at just now: not due again.
	if claim() != 1 || claim() != 0 {
		t.Error("a new pull request is not claimed exactly once")
	}
	// A person's comment makes it due at once.
	if err := s.NoteOwnedFeedback(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	if claim() != 1 {
		t.Error("a comment did not make the pull request due")
	}
	// An iteration that takes the comment up starts the attempts over.
	run, _, _, err := s.QueueRun(ctx, NewRun{
		Kind: KindIteration, OwnedPRID: &o.ID, OrgID: f.org.ID, RepositoryID: f.repo.ID, PRNumber: 20,
		HeadSHA: "c1", BaseSHA: "base", Trigger: TriggerComment, Harness: "claude-code", Prompt: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.OwnedIterationStarted(ctx, o.ID, run.ID, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetOwnedPullRequest(ctx, o.ID); got.Attempts != 1 || got.Phase != PhaseWorking || got.FeedbackAt == nil {
		t.Errorf("after an iteration nobody asked for: %+v", got)
	}
	if err := s.OwnedIterationStarted(ctx, o.ID, run.ID, true, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetOwnedPullRequest(ctx, o.ID)
	if got.Attempts != 0 || got.FeedbackAt != nil || got.LastRunID == nil || *got.LastRunID != run.ID {
		t.Errorf("after an iteration for a comment: %+v", got)
	}
	// A pushed commit goes back to waiting for its checks, due at once.
	if err := s.SetOwnedHead(ctx, o.ID, "c2"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetOwnedPullRequest(ctx, o.ID); got.HeadSHA != "c2" || got.Phase != PhaseChecking || claim() != 1 {
		t.Errorf("after a push: %+v", got)
	}
	// Released by a person of the org, and of no other: gone from the list.
	other := newFixture(t, s, "bob")
	if err := s.ReleaseOwnedPullRequest(ctx, other.org.ID, o.ID); err != ErrNotFound {
		t.Errorf("released by another org: %v", err)
	}
	if err := s.ReleaseOwnedPullRequest(ctx, f.org.ID, o.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListOwnedPullRequests(ctx, f.org.ID); len(list) != 0 || claim() != 0 {
		t.Errorf("a released pull request is still looked after: %+v", list)
	}
	if err := s.ReleaseOwnedPullRequest(ctx, f.org.ID, o.ID); err != ErrNotFound {
		t.Errorf("released twice: %v", err)
	}
}

func TestDeleteRun(t *testing.T) {
	s := testStore(t)
	f := newFixture(t, s, "alice")
	other := newFixture(t, s, "bob")
	ctx := AsSystem(context.Background())
	runner := f.onlineRunner(t, "r1", 1)
	queued, _, _ := f.queue(t, 7, "sha1", TriggerWebhook)
	run, err := s.ClaimRun(ctx, []string{runner.ID})
	if err != nil || run == nil || run.ID != queued.ID {
		t.Fatalf("claim: %+v, %v", run, err)
	}
	if err := s.AppendRunLog(ctx, run.ID, "phase", "started"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FinishRun(ctx, run.ID, RunSucceeded, "", "fine", "https://github.invalid/pull/7#pullrequestreview-5",
		[]FindingRow{{Path: "a.go", StartLine: 1, EndLine: 1, Severity: "info", Body: "b"}}); err != nil || !ok {
		t.Fatalf("finish: %v, %v", ok, err)
	}
	// Only the org it belongs to can remove it.
	if err := s.DeleteRun(ctx, other.org.ID, run.ID); err != ErrNotFound {
		t.Errorf("removed by another org: %v", err)
	}
	if err := s.DeleteRun(ctx, f.org.ID, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRun(ctx, f.org.ID, run.ID); err != ErrNotFound {
		t.Errorf("the run after removal: %v", err)
	}
	// Its log and findings go with it, and its review is no longer known.
	if log, _ := s.ListRunLog(ctx, run.ID, 0, 10); len(log) != 0 {
		t.Errorf("log left behind: %+v", log)
	}
	if findings, _ := s.ListFindings(ctx, run.ID); len(findings) != 0 {
		t.Errorf("findings left behind: %+v", findings)
	}
	if ok, _ := s.PullRequestReviewed(ctx, f.repo.ID, 7); ok {
		t.Error("the pull request still counts as reviewed")
	}
	if err := s.DeleteRun(ctx, f.org.ID, run.ID); err != ErrNotFound {
		t.Errorf("removed twice: %v", err)
	}
}

func TestFollowUpIssueClaim(t *testing.T) {
	s := testStore(t)
	f := newFixture(t, s, "alice")
	ctx := AsSystem(context.Background())
	fu, err := s.InsertFollowUp(ctx, &FollowUp{OrgID: f.org.ID, RepositoryID: f.repo.ID, PRNumber: 9, Task: "rename it"})
	if err != nil {
		t.Fatal(err)
	}
	claim := func() bool {
		t.Helper()
		ok, err := s.ClaimFollowUpIssue(ctx, fu.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	// Claimed once; a second caller does not get it while the claim holds.
	if !claim() || claim() {
		t.Error("the issue is not claimed exactly once")
	}
	// A claim whose server died expires.
	if _, err := s.pool.Exec(ctx, `UPDATE follow_ups SET issue_claimed_at = now() - $2::interval WHERE id=$1`, fu.ID, IssueClaimExpiry+time.Minute); err != nil {
		t.Fatal(err)
	}
	if !claim() {
		t.Error("an expired claim is not taken over")
	}
	// Opened: not claimed again, however old the claim.
	if err := s.SetFollowUpIssue(ctx, fu.ID, 50, "https://github.invalid/issues/50", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE follow_ups SET issue_claimed_at = now() - interval '1 day' WHERE id=$1`, fu.ID); err != nil {
		t.Fatal(err)
	}
	if claim() {
		t.Error("a follow-up with an issue was claimed")
	}
	// Given up on: not claimed again either.
	other, _ := s.InsertFollowUp(ctx, &FollowUp{OrgID: f.org.ID, RepositoryID: f.repo.ID, PRNumber: 9, Task: "and the docs"})
	if err := s.SetFollowUpIssue(ctx, other.ID, 0, "", "issues are turned off in the repository"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.ClaimFollowUpIssue(ctx, other.ID); ok {
		t.Error("a follow-up that was given up on was claimed")
	}
}
