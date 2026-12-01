package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDigests(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "bob")
	connID, err := s.NewID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertConnection(ctx, &Connection{ID: connID, OrgID: &f.org.ID, Kind: KindGitHubUser, Name: "bob", Slug: "bob",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "bob-user"}); err != nil {
		t.Fatal(err)
	}
	next := time.Now().Add(-time.Minute).Truncate(time.Second)
	d, err := s.InsertDigest(ctx, &Digest{
		OrgID: f.org.ID, ConnectionID: connID, Name: "mornings", Login: "bob",
		Repositories: []DigestRepository{{FullName: "upstream/project", PullRequests: true, Issues: true, Unreviewed: true}, {FullName: "bob/repo"}},
		Prompt:       "skip bots",
		Times:        []string{"09:00"}, Weekdays: []int32{1, 2, 3, 4, 5}, TimeZone: "Europe/Vilnius",
		StaleAfterSeconds: 4 * 24 * 3600, RemindEverySeconds: 24 * 3600,
		WebhookURL: "https://hooks.invalid/x", EncWebhookSecret: []byte("sealed"), Format: FormatSlack, Enabled: true,
		NextDueAt: &next, CreatedBy: &f.user.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.ConnectionLogin != "bob" || d.ConnectionName != "bob" || len(d.Repositories) != 2 || !d.Repositories[0].Unreviewed || d.Repositories[1].PullRequests ||
		d.TimeZone != "Europe/Vilnius" || len(d.Weekdays) != 5 || string(d.EncWebhookSecret) != "sealed" || d.NextDueAt == nil {
		t.Errorf("digest = %+v", d)
	}
	if _, err := s.InsertDigest(ctx, &Digest{OrgID: f.org.ID, ConnectionID: connID, Name: "mornings", Login: "bob"}); err != ErrConflict {
		t.Errorf("a second digest with the same name: %v, want ErrConflict", err)
	}
	if list, err := s.ListDigests(ctx, f.org.ID); err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// Due: claimed once, then left alone for the lease.
	due, err := s.ClaimDueDigests(ctx, time.Minute, 10)
	if err != nil || len(due) != 1 || due[0].ID != d.ID {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if due, _ := s.ClaimDueDigests(ctx, time.Minute, 10); len(due) != 0 {
		t.Errorf("claimed again within the lease: %+v", due)
	}
	later := time.Now().Add(time.Hour)
	cursor := time.Now().Truncate(time.Second)
	if err := s.SetDigestLooked(ctx, d.ID, &later, &cursor, "GitHub rate limited the token", ""); err != nil {
		t.Fatal(err)
	}
	d, _ = s.GetDigest(ctx, f.org.ID, d.ID)
	if !d.CursorAt.Equal(cursor) || d.LastError == "" || d.NextDueAt == nil || !d.NextDueAt.After(time.Now()) {
		t.Errorf("after a look: %+v", d)
	}
	if due, _ := s.ClaimDueDigests(ctx, time.Minute, 10); len(due) != 0 {
		t.Errorf("claimed although not due: %+v", due)
	}

	// A digest's run has no repository and is listed by its digest.
	events := []byte(`[{"key":"opened:upstream/project#3"}]`)
	run, created, _, err := s.QueueRun(ctx, NewRun{Kind: KindDigest, OrgID: f.org.ID, DigestID: &d.ID, DigestEvents: events,
		DigestCursor: &cursor, Trigger: TriggerSchedule, Harness: "claude-code", Prompt: "p", PRTitle: "mornings"})
	if err != nil || !created {
		t.Fatalf("queue a digest run: %v", err)
	}
	var storedEvents []map[string]string
	if err := json.Unmarshal(run.DigestEvents, &storedEvents); err != nil {
		t.Fatalf("events %q: %v", run.DigestEvents, err)
	}
	if run.RepositoryID != "" || run.Repository != "" || run.DigestID == nil || *run.DigestID != d.ID || run.DigestName != "mornings" ||
		len(storedEvents) != 1 || storedEvents[0]["key"] != "opened:upstream/project#3" || run.DigestCursor == nil || !run.DigestCursor.Equal(cursor) {
		t.Errorf("digest run = %+v", run)
	}
	if _, _, _, err := s.QueueRun(ctx, NewRun{Kind: KindDigest, OrgID: f.org.ID, RepositoryID: f.repo.ID, DigestID: &d.ID, Trigger: TriggerManual, Harness: "h", Prompt: "p"}); err == nil {
		t.Error("a digest run with a repository was accepted")
	}
	// A second run replaces the first, and nothing is due while one is active.
	second, _, superseded, err := s.QueueRun(ctx, NewRun{Kind: KindDigest, OrgID: f.org.ID, DigestID: &d.ID, Trigger: TriggerManual, Harness: "h", Prompt: "p"})
	if err != nil || len(superseded) != 1 || superseded[0].ID != run.ID {
		t.Fatalf("second run: superseded %+v, %v", superseded, err)
	}
	if err := s.SetDigestLooked(ctx, d.ID, &next, nil, "", "run queued"); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.ClaimDueDigests(ctx, time.Minute, 10); len(due) != 0 {
		t.Errorf("claimed while a run is active: %+v", due)
	}
	if runs, err := s.ListDigestRuns(ctx, f.org.ID, d.ID, 10); err != nil || len(runs) != 2 || runs[0].ID != second.ID {
		t.Errorf("digest runs = %+v, %v", runs, err)
	}
	if runs, err := s.ListRuns(ctx, f.org.ID, "", 10); err != nil || len(runs) != 2 {
		t.Errorf("all runs = %+v, %v", runs, err)
	}
	if err := s.SetDigestRun(ctx, d.ID, second.ID); err != nil {
		t.Fatal(err)
	}

	// What it remembers and what it said.
	if err := s.UpsertDigestItems(ctx, []DigestItem{
		{DigestID: d.ID, OrgID: f.org.ID, Key: "memory:upstream/project#3", Kind: "memory", Repository: "upstream/project", Number: 3, State: []byte(`{"head":"a"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertDigestItems(ctx, []DigestItem{
		{DigestID: d.ID, OrgID: f.org.ID, Key: "memory:upstream/project#3", Kind: "memory", Repository: "upstream/project", Number: 3, Title: "T", State: []byte(`{"head":"b"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Truncate(time.Second)
	if err := s.MarkDigestItemsSent(ctx, []DigestItem{
		{DigestID: d.ID, OrgID: f.org.ID, Key: "opened:upstream/project#3", Kind: "opened", Repository: "upstream/project", Number: 3, Text: "alice opened #3"},
		{DigestID: d.ID, OrgID: f.org.ID, Key: "stale:upstream/project#8", Kind: "stale", Repository: "upstream/project", Number: 8, Text: "no review"},
	}, at); err != nil {
		t.Fatal(err)
	}
	items, err := s.ListDigestItems(ctx, d.ID)
	if err != nil || len(items) != 3 {
		t.Fatalf("items = %+v, %v", items, err)
	}
	byKey := map[string]DigestItem{}
	for _, i := range items {
		byKey[i.Key] = i
	}
	if m := byKey["memory:upstream/project#3"]; string(m.State) != `{"head": "b"}` && string(m.State) != `{"head":"b"}` || m.Title != "T" || m.LastSentAt != nil {
		t.Errorf("memory = %+v (%s)", m, m.State)
	}
	if o := byKey["opened:upstream/project#3"]; o.LastSentAt == nil || !o.LastSentAt.Equal(at) || o.Text != "alice opened #3" {
		t.Errorf("opened = %+v", o)
	}
	if err := s.ForgetDigestTarget(ctx, d.ID, "upstream/project", 3); err != nil {
		t.Fatal(err)
	}
	if items, _ := s.ListDigestItems(ctx, d.ID); len(items) != 1 || items[0].Key != "stale:upstream/project#8" {
		t.Errorf("after forgetting #3: %+v", items)
	}
	if err := s.DigestSent(ctx, d.ID, cursor.Add(time.Minute), at); err != nil {
		t.Fatal(err)
	}
	d, _ = s.GetDigest(ctx, f.org.ID, d.ID)
	if !d.CursorAt.Equal(cursor.Add(time.Minute)) || d.LastSentAt == nil || d.LastError != "" || d.LastRunID == nil || *d.LastRunID != second.ID {
		t.Errorf("after sending: %+v", d)
	}
	if err := s.InsertDigestDelivery(ctx, &DigestDelivery{DigestID: d.ID, OrgID: f.org.ID, RunID: &second.ID, Attempt: 1, StatusCode: 200, Response: "ok"}); err != nil {
		t.Fatal(err)
	}
	if ds, err := s.ListDigestDeliveries(ctx, f.org.ID, d.ID, 10); err != nil || len(ds) != 1 || ds[0].StatusCode != 200 {
		t.Errorf("deliveries = %+v, %v", ds, err)
	}

	// Update keeps the secret unless told to replace it, and the cursor.
	d.Name, d.Prompt, d.IntervalSeconds, d.Times, d.Weekdays, d.EncWebhookSecret = "evenings", "everything", 7200, nil, nil, nil
	updated, err := s.UpdateDigest(ctx, d, false)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "evenings" || updated.IntervalSeconds != 7200 || len(updated.Times) != 0 || string(updated.EncWebhookSecret) != "sealed" ||
		!updated.CursorAt.Equal(cursor.Add(time.Minute)) {
		t.Errorf("updated = %+v", updated)
	}
	updated.EncWebhookSecret = nil
	if updated, err = s.UpdateDigest(ctx, updated, true); err != nil || len(updated.EncWebhookSecret) != 0 {
		t.Errorf("secret removed: %+v, %v", updated.EncWebhookSecret, err)
	}

	// Deleting takes the runs, items and deliveries with it.
	if err := s.DeleteDigest(ctx, f.org.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	if runs, _ := s.ListRuns(ctx, f.org.ID, "", 10); len(runs) != 0 {
		t.Errorf("runs left after deleting the digest: %+v", runs)
	}
	if err := s.DeleteDigest(ctx, f.org.ID, d.ID); err != ErrNotFound {
		t.Errorf("deleting again: %v", err)
	}
}

func TestDigestRunsNeedANewRunner(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "carl")
	connID, _ := s.NewID(ctx)
	if _, err := s.InsertConnection(ctx, &Connection{ID: connID, OrgID: &f.org.ID, Kind: KindGitHubUser, Name: "carl", Slug: "carl",
		BaseURL: "https://github.invalid", APIURL: "https://api.github.invalid", ExternalID: "carl-user"}); err != nil {
		t.Fatal(err)
	}
	d, err := s.InsertDigest(ctx, &Digest{OrgID: f.org.ID, ConnectionID: connID, Name: "d", Login: "carl", IntervalSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := s.CreateRunner(ctx, f.org.ID, "old", nil, 2, false, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, err := s.RegisterRunner(ctx, token, "host", "v0.0.15")
	if err != nil {
		t.Fatal(err)
	}
	seen := func(version string) {
		if err := s.RunnerSeen(ctx, r.ID, "host", version, []string{"claude-code"}); err != nil {
			t.Fatal(err)
		}
	}
	seen("v0.0.15")
	// A runner that reports nonsense neither breaks dispatch nor fits.
	_, token2, err := s.CreateRunner(ctx, f.org.ID, "odd", nil, 1, false, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	odd, _, _, err := s.RegisterRunner(ctx, token2, "host", "v99999999999.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RunnerSeen(ctx, odd.ID, "host", "v99999999999.0.0", nil); err != nil {
		t.Fatal(err)
	}

	// A look outside the schedule is claimed once; a second claim waits.
	if ok, err := s.ClaimDigest(ctx, d.ID, time.Minute); err != nil || !ok {
		t.Fatalf("claim = %t, %v", ok, err)
	}
	if ok, _ := s.ClaimDigest(ctx, d.ID, time.Minute); ok {
		t.Error("claimed twice within the lease")
	}
	// Recording the look's outcome releases the claim.
	later := time.Now().Add(time.Hour)
	if err := s.SetDigestLooked(ctx, d.ID, &later, nil, "", "nothing new to say"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetDigest(ctx, f.org.ID, d.ID); got.LookedAt == nil || got.LastOutcome != "nothing new to say" {
		t.Errorf("after a look: %+v", got)
	}
	if ok, err := s.ClaimDigest(ctx, d.ID, time.Minute); err != nil || !ok {
		t.Fatalf("claim after the look was recorded = %t, %v", ok, err)
	}
	if err := s.SetDigestLooked(ctx, d.ID, &later, nil, "", "run queued"); err != nil {
		t.Fatal(err)
	}

	run, _, _, err := s.QueueRun(ctx, NewRun{Kind: KindDigest, OrgID: f.org.ID, DigestID: &d.ID, Trigger: TriggerManual, Harness: "claude-code", Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	// A run in flight keeps the digest from being looked at again.
	if ok, _ := s.ClaimDigest(ctx, d.ID, time.Minute); ok {
		t.Error("claimed while a run is queued")
	}
	// A runner from before digests existed would fail the run; it waits.
	if claimed, err := s.ClaimRun(ctx, []string{r.ID, odd.ID}); err != nil || claimed != nil {
		t.Fatalf("an old runner took a digest run: %+v, %v", claimed, err)
	}
	waiting, _ := s.GetRun(ctx, f.org.ID, run.ID)
	if waiting.Status != RunQueued || !strings.Contains(waiting.StatusDetail, "new enough for digests") {
		t.Errorf("waiting run = %s %q", waiting.Status, waiting.StatusDetail)
	}
	// A review is taken by the same runner.
	review, _, _ := f.queue(t, 1, "sha", "manual")
	if claimed, err := s.ClaimRun(ctx, []string{r.ID}); err != nil || claimed == nil || claimed.ID != review.ID {
		t.Fatalf("the old runner did not take a review: %+v, %v", claimed, err)
	}
	// Upgraded, or on a build that is not a release, it takes the digest run
	// too. Each requeue uses an attempt, so the last claim stays running.
	for _, version := range []string{"v0.0.16-3-gabc1234-dirty", "dev"} {
		seen(version)
		claimed, err := s.ClaimRun(ctx, []string{r.ID})
		if err != nil || claimed == nil || claimed.ID != run.ID {
			t.Fatalf("runner at %s did not take the digest run: %+v, %v", version, claimed, err)
		}
		if _, err := s.RequeueRun(ctx, run.ID, "again"); err != nil {
			t.Fatal(err)
		}
	}
	seen("v0.0.16")
	if claimed, err := s.ClaimRun(ctx, []string{r.ID}); err != nil || claimed == nil || claimed.ID != run.ID {
		t.Fatalf("runner at v0.0.16 did not take the digest run: %+v, %v", claimed, err)
	}
	counts, err := s.ActiveRunCounts(ctx, f.org.ID)
	if err != nil || counts[r.ID] != 2 {
		t.Errorf("active runs = %v, %v; want 2 on the runner", counts, err)
	}
}
