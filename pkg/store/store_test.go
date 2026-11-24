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

// testStore returns a Store on a fresh, migrated database. The tests need a
// real Postgres: run them with `make test-db`, or set
// REAGENT_TEST_DATABASE_URL to a server where databases can be created.
func testStore(t *testing.T) *Store {
	t.Helper()
	admin := os.Getenv("REAGENT_TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("REAGENT_TEST_DATABASE_URL is not set; run `make test-db`")
	}
	ctx := AsSystem(context.Background())
	name := fmt.Sprintf("reagent_test_%d", time.Now().UnixNano())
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
}

func TestTenantIsolation(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	alice, aliceOrg := signIn(t, s, "alice")
	bob, bobOrg := signIn(t, s, "bob")

	if _, err := s.OrgForUser(ctx, aliceOrg.Slug, bob.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob can load alice's org: %v", err)
	}
	r, _, err := s.CreateRunner(ctx, aliceOrg.ID, "laptop", nil, 1, time.Hour)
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
	_, token, err := s.CreateRunner(ctx, org.ID, "laptop", nil, 1, time.Hour)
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
	_, expired, err := s.CreateRunner(ctx, org.ID, "late", nil, 1, -time.Minute)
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
	_, token, err := f.s.CreateRunner(ctx, f.org.ID, name, labels, maxParallel, time.Hour)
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
	r, _, err := s.CreateRunner(ctx, org.ID, "laptop", []string{"linux"}, 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateRunner(ctx, org.ID, "desktop", nil, 1, time.Hour); err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdateRunner(ctx, org.ID, r.ID, "workstation", []string{"gpu", "linux"}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "workstation" || got.MaxParallel != 4 || strings.Join(got.Labels, ",") != "gpu,linux" {
		t.Errorf("updated runner = %+v", got)
	}
	// Clearing labels stores an empty list, not NULL.
	if got, err = s.UpdateRunner(ctx, org.ID, r.ID, "workstation", nil, 4); err != nil || got.Labels == nil || len(got.Labels) != 0 {
		t.Errorf("clearing labels: %+v, %v", got, err)
	}
	if _, err := s.UpdateRunner(ctx, org.ID, r.ID, "desktop", nil, 1); !errors.Is(err, ErrConflict) {
		t.Errorf("taking another runner's name: %v", err)
	}
	if _, err := s.UpdateRunner(ctx, other.ID, r.ID, "stolen", nil, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("updating through another org: %v", err)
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
	r, _, _ := s.CreateRunner(ctx, org.ID, "r", nil, 1, time.Hour)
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
