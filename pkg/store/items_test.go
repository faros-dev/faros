package store

import (
	"context"
	"testing"
	"time"
)

func TestItems(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	if !f.repo.ItemsTracked {
		t.Fatal("a reviewed repository is not tracked")
	}
	now := time.Now().UTC().Truncate(time.Second)
	closed := now.Add(-time.Hour)
	items := []*Item{
		{Kind: ItemIssue, Number: 1, Title: "bug", State: ItemOpen, Author: "ann", Assignees: []string{"bob"},
			Labels: []ItemLabel{{Name: "kind/bug", Color: "d73a4a"}}, CreatedAt: now, UpdatedAt: now},
		{Kind: ItemIssue, Number: 2, Title: "old", State: ItemClosed, CreatedAt: now, UpdatedAt: closed, ClosedAt: &closed},
		{Kind: ItemPull, Number: 3, Title: "fix", State: ItemOpen, RequestedReviewers: []string{"cid"},
			Reviews: []ItemReview{{Login: "dee", State: "APPROVED", SubmittedAt: now}}, ReviewState: "approved",
			CreatedAt: now, UpdatedAt: now.Add(-time.Minute)},
	}
	if err := s.UpsertItems(ctx, f.org.ID, f.repo.ID, items); err != nil {
		t.Fatal(err)
	}
	// An update replaces what was there.
	items[0].Title, items[0].Labels = "bug, retitled", nil
	if err := s.UpsertItems(ctx, f.org.ID, f.repo.ID, items[:1]); err != nil {
		t.Fatal(err)
	}

	open, err := s.ListItems(ctx, f.org.ID, ItemQuery{Kind: ItemIssue})
	if err != nil || len(open) != 1 {
		t.Fatalf("open issues = %v, %v", open, err)
	}
	if it := open[0]; it.Title != "bug, retitled" || len(it.Labels) != 0 || it.RepositoryName != "alice/repo" || it.Assignees[0] != "bob" {
		t.Errorf("issue = %+v", it)
	}
	all, _ := s.ListItems(ctx, f.org.ID, ItemQuery{Kind: ItemIssue, States: []string{ItemOpen, ItemClosed}})
	if len(all) != 2 {
		t.Errorf("all issues: %d, want 2", len(all))
	}
	pulls, _ := s.ListItems(ctx, f.org.ID, ItemQuery{Kind: ItemPull})
	if len(pulls) != 1 || pulls[0].Reviews[0].Login != "dee" || pulls[0].ReviewState != "approved" {
		t.Errorf("pulls = %+v", pulls)
	}
	counts, err := s.OpenItemCounts(ctx, f.org.ID)
	if err != nil || counts[f.repo.ID][ItemIssue] != 1 || counts[f.repo.ID][ItemPull] != 1 {
		t.Errorf("counts = %v, %v", counts, err)
	}

	// Another organization sees none of it, even when it asks for the repository.
	g := newFixture(t, s, "bob")
	if other, _ := s.ListItems(WithOrg(context.Background(), g.org.ID), g.org.ID,
		ItemQuery{Kind: ItemIssue, RepositoryIDs: []string{f.repo.ID}}); len(other) != 0 {
		t.Errorf("another org sees %d items", len(other))
	}
	if other, _ := s.ListItems(WithOrg(context.Background(), g.org.ID), f.org.ID, ItemQuery{Kind: ItemIssue}); len(other) != 0 {
		t.Errorf("row-level security let %d items through", len(other))
	}

	// Open items no longer listed are forgotten; closed ones age out.
	if err := s.ForgetOpenItemsExcept(ctx, f.repo.ID, ItemIssue, []int{}); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetClosedItemsBefore(ctx, f.repo.ID, now); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.ListItems(ctx, f.org.ID, ItemQuery{Kind: ItemIssue, States: []string{ItemOpen, ItemClosed}}); len(left) != 0 {
		t.Errorf("issues left: %d", len(left))
	}

	// Claiming: due once, then not again within the interval, and again when asked.
	due, err := s.ClaimRepositoriesToSync(ctx, 10, time.Hour)
	if err != nil || len(due) != 2 {
		t.Fatalf("due = %v, %v; want both fixtures' repositories", due, err)
	}
	if due, _ = s.ClaimRepositoriesToSync(ctx, 10, time.Hour); len(due) != 0 {
		t.Errorf("claimed again within the interval: %v", due)
	}
	if err := s.SetRepositorySync(ctx, f.repo.ID, ItemSyncResult{Cursor: &now, FullAt: &now, Error: "partly"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestItemSync(ctx, f.org.ID, nil); err != nil {
		t.Fatal(err)
	}
	due, _ = s.ClaimRepositoriesToSync(ctx, 10, time.Hour)
	if len(due) != 1 || due[0].ID != f.repo.ID || due[0].Cursor == nil || !due[0].Cursor.Equal(now) {
		t.Errorf("after asking: %+v", due)
	}
	repo, _ := s.GetRepository(ctx, f.org.ID, f.repo.ID)
	if repo.ItemsSyncedAt == nil || repo.ItemsSyncError != "partly" {
		t.Errorf("repository = %+v", repo)
	}

	// Untracking forgets the copy and is no longer due.
	if repo, err = s.SetRepositoryItemsTracked(ctx, f.org.ID, f.repo.ID, false); err != nil || repo.ItemsTracked || repo.ItemsSyncedAt != nil {
		t.Fatalf("untrack: %+v, %v", repo, err)
	}
	if left, _ := s.ListItems(ctx, f.org.ID, ItemQuery{Kind: ItemPull}); len(left) != 0 {
		t.Errorf("pulls left after untracking: %d", len(left))
	}

	// A sync that was running when tracking went off finishes afterwards:
	// what it read is not stored, counted or recorded as a sync.
	if err := s.UpsertItems(ctx, f.org.ID, f.repo.ID, items); err != nil {
		t.Fatal(err)
	}
	var stored int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM repository_items WHERE repository_id=$1`, f.repo.ID).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("a late sync stored %d items (%v)", stored, err)
	}
	if counts, _ := s.OpenItemCounts(ctx, f.org.ID); len(counts[f.repo.ID]) != 0 {
		t.Errorf("an untracked repository is counted: %v", counts[f.repo.ID])
	}
	if err := s.SetRepositorySync(ctx, f.repo.ID, ItemSyncResult{Cursor: &now}); err != nil {
		t.Fatal(err)
	}
	if repo, _ = s.GetRepository(ctx, f.org.ID, f.repo.ID); repo.ItemsSyncedAt != nil {
		t.Errorf("a late sync marked an untracked repository synced: %v", repo.ItemsSyncedAt)
	}
}

func TestSavedViews(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	g := newFixture(t, s, "bob")
	v, err := s.CreateSavedView(ctx, &SavedView{OrgID: f.org.ID, UserID: f.user.ID, Page: "pulls", Name: "mine", Query: "author=@me"})
	if err != nil {
		t.Fatal(err)
	}
	pinned, name := true, "my pulls"
	if v, err = s.UpdateSavedView(ctx, f.org.ID, f.user.ID, v.ID, &name, nil, &pinned); err != nil || !v.Pinned || v.Name != name || v.Query != "author=@me" {
		t.Fatalf("update: %+v, %v", v, err)
	}
	if _, err := s.UpdateSavedView(ctx, f.org.ID, g.user.ID, v.ID, &name, nil, nil); err != ErrNotFound {
		t.Errorf("someone else updated it: %v", err)
	}
	if views, _ := s.ListSavedViews(ctx, f.org.ID, g.user.ID); len(views) != 0 {
		t.Errorf("someone else sees %d views", len(views))
	}
	if err := s.DeleteSavedView(ctx, f.org.ID, g.user.ID, v.ID); err != ErrNotFound {
		t.Errorf("someone else deleted it: %v", err)
	}
	if err := s.DeleteSavedView(ctx, f.org.ID, f.user.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	if views, _ := s.ListSavedViews(ctx, f.org.ID, f.user.ID); len(views) != 0 {
		t.Errorf("views left: %d", len(views))
	}
}

// TestItemsUntrackDuringUpsert interleaves turning tracking off with a sync
// storing items in another transaction: whichever goes first, nothing of the
// sync's is left once tracking is off.
func TestItemsUntrackDuringUpsert(t *testing.T) {
	s := testStore(t)
	ctx := AsSystem(context.Background())
	f := newFixture(t, s, "alice")
	now := time.Now().UTC()
	items := []*Item{{Kind: ItemIssue, Number: 1, Title: "bug", State: ItemOpen, CreatedAt: now, UpdatedAt: now}}

	// Tracking goes off in a transaction that has deleted the items but not
	// yet committed, the way SetRepositoryItemsTracked does it.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `UPDATE repositories SET items_tracked=false WHERE id=$1`, f.repo.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM repository_items WHERE repository_id=$1`, f.repo.ID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- s.UpsertItems(ctx, f.org.ID, f.repo.ID, items) }()
	select {
	case err := <-done:
		t.Fatalf("the upsert did not wait for tracking to be turned off (err %v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var stored int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM repository_items WHERE repository_id=$1`, f.repo.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Errorf("%d items of an untracked repository were left behind", stored)
	}
}
