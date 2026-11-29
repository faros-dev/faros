package server

import (
	"context"
	"testing"
	"time"

	"github.com/railgrid/reagent/pkg/store"
)

// A rule's credential stays with the run. Otherwise the credential of the
// runner that takes the run replaces the organization's default, and a run
// that moves to a runner without one goes back to the default.
func TestRunnerCredentialPrecedence(t *testing.T) {
	s := testServer(t)
	ctx := store.AsSystem(context.Background())
	user, err := s.store.SignIn(ctx, store.SignInParams{Provider: store.ProviderDev, Subject: "alice", Login: "alice", Name: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	orgs, err := s.store.ListOrgs(ctx, user.ID)
	if err != nil || len(orgs) == 0 {
		t.Fatalf("orgs: %v, %v", orgs, err)
	}
	org := orgs[0]
	id, err := s.store.NewID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := s.store.InsertConnection(ctx, &store.Connection{ID: id, OrgID: &org.ID, Kind: store.KindGitHub, Name: "app",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "42"})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := s.store.BindInstallation(ctx, conn.ID, org.ID, store.InstallationDetails{ExternalID: "1", AccountName: "upstream"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SyncRepositories(ctx, inst, []store.RepositoryDetails{{ExternalID: "500", FullName: "upstream/project"}}, true); err != nil {
		t.Fatal(err)
	}
	repos, err := s.store.ListRepositories(ctx, org.ID)
	if err != nil || len(repos) != 1 {
		t.Fatalf("repositories: %v, %v", repos, err)
	}

	credential := func(name string, def bool) *store.ModelCredential {
		t.Helper()
		id, _ := s.store.NewID(ctx)
		c, err := s.store.InsertModelCredential(ctx, &store.ModelCredential{ID: id, OrgID: org.ID, Name: name,
			Kind: store.ModelKindAnthropic, AuthScheme: store.AuthAPIKey, EncSecret: []byte("sealed"), SecretHint: "hint", IsDefault: def})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	orgDefault, ofRunner, ofRule := credential("default", true), credential("runner", false), credential("rule", false)

	runner := func(name string, cred *string) *store.Runner {
		t.Helper()
		r, _, err := s.store.CreateRunner(ctx, org.ID, name, nil, 1, false, cred, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	plain, own := runner("plain", nil), runner("own", &ofRunner.ID)

	pr := int32(0)
	queue := func(c *store.ModelCredential, source string) *store.Run {
		t.Helper()
		pr++
		n := store.NewRun{OrgID: org.ID, RepositoryID: repos[0].ID, PRNumber: pr, HeadSHA: "head", BaseSHA: "base",
			Trigger: "manual", Harness: "claude-code", Prompt: "p", ModelCredentialSource: source}
		if c != nil {
			n.ModelCredentialID, n.ModelCredentialName = &c.ID, c.Name
		}
		run, _, _, err := s.store.QueueRun(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	// settle hands run to r and returns the credential it would run on, as
	// stored.
	settle := func(run *store.Run, r *store.Runner) (string, string) {
		t.Helper()
		if err := s.runnerCredential(ctx, run, r); err != nil {
			t.Fatal(err)
		}
		got, err := s.store.GetRun(ctx, org.ID, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.ModelCredentialName != run.ModelCredentialName || got.ModelCredentialSource != run.ModelCredentialSource {
			t.Errorf("stored %s/%s, in memory %s/%s", got.ModelCredentialName, got.ModelCredentialSource,
				run.ModelCredentialName, run.ModelCredentialSource)
		}
		return got.ModelCredentialName, got.ModelCredentialSource
	}

	if name, source := settle(queue(orgDefault, store.CredentialDefault), plain); name != "default" || source != store.CredentialDefault {
		t.Errorf("default on a runner without a credential: %s/%s", name, source)
	}
	if name, source := settle(queue(ofRule, store.CredentialRule), own); name != "rule" || source != store.CredentialRule {
		t.Errorf("a rule's credential on a runner with its own: %s/%s", name, source)
	}
	if name, source := settle(queue(nil, ""), own); name != "runner" || source != store.CredentialRunner {
		t.Errorf("no default, runner with its own: %s/%s", name, source)
	}

	moved := queue(orgDefault, store.CredentialDefault)
	if name, source := settle(moved, own); name != "runner" || source != store.CredentialRunner {
		t.Errorf("default on a runner with its own: %s/%s", name, source)
	}
	if name, source := settle(moved, plain); name != "default" || source != store.CredentialDefault {
		t.Errorf("after moving to a runner without a credential: %s/%s", name, source)
	}

	// Deleting the credential leaves the runner on the default.
	if err := s.store.DeleteModelCredential(ctx, org.ID, ofRunner.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.store.GetRunner(ctx, org.ID, own.ID); err != nil || got.ModelCredentialID != nil {
		t.Errorf("runner after its credential was deleted: %+v, %v", got, err)
	}
}
