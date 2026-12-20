package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

// The server keeps a copy of the issues and pull requests of tracked
// repositories, so the UI can filter them across every repository at once.
//
// Each tracked repository is read every few minutes. The first read takes all
// open items and the ones updated in the history window; after that, only
// what was updated since the last read, which is usually a single request per
// kind. Every few hours the open items are read in full again, which finds the
// ones that were deleted or moved to another repository: those stop being
// listed as open without ever being updated.
const (
	// itemSyncTick is how often the server looks for repositories that are due.
	itemSyncTick = 15 * time.Second
	// itemSyncBatch bounds how many repositories one tick takes.
	itemSyncBatch = 10
	// itemSyncInterval is how long a copy may age before it is read again.
	itemSyncInterval = 5 * time.Minute
	// itemFullInterval is how often the open items are read in full.
	itemFullInterval = 6 * time.Hour
	// itemHistory is how long closed items are kept after they close.
	itemHistory = 90 * 24 * time.Hour
	// itemSyncTimeout bounds the work for one repository.
	itemSyncTimeout = 3 * time.Minute
	// itemMaxPages bounds the pages read for one list.
	itemMaxPages = 30
	// itemCursorSkew reads a little before the cursor, so an item updated
	// while the last read ran is not missed.
	itemCursorSkew = 2 * time.Minute
	// itemRateLimitWait is how long to wait after a rate limit GitHub did not
	// say the end of.
	itemRateLimitWait = 15 * time.Minute
	// itemListLimit bounds how many items one ListItems answer carries.
	itemListLimit = 5000
)

// itemPermissions is what a token for reading items needs.
var itemPermissions = map[string]string{
	"metadata":      "read",
	"issues":        "read",
	"pull_requests": "read",
	"checks":        "read",
	"statuses":      "read",
}

// runItemSync keeps tracked repositories' items copied until ctx ends.
func (s *Server) runItemSync(ctx context.Context) {
	ticker := time.NewTicker(itemSyncTick)
	defer ticker.Stop()
	for {
		s.syncDueItems(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// syncDueItems reads every repository that is due, once.
func (s *Server) syncDueItems(ctx context.Context) {
	due, err := s.store.ClaimRepositoriesToSync(ctx, itemSyncBatch, itemSyncInterval)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("could not look up repositories to sync", "error", err)
		}
		return
	}
	// A rate limit is the token's: the connection's other repositories would
	// run into it too.
	limited := map[string]bool{}
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		t, err := s.store.RepositoryTarget(ctx, d.OrgID, d.ID)
		if err != nil {
			// Removed since it was claimed.
			continue
		}
		if limited[t.Connection.ID] {
			// Its turn comes again at the next interval.
			continue
		}
		syncCtx, cancel := context.WithTimeout(ctx, itemSyncTimeout)
		if s.syncItems(syncCtx, t, d) {
			limited[t.Connection.ID] = true
		}
		cancel()
	}
}

// syncItems reads one repository's issues and pull requests into the copy
// and records how it went.
func (s *Server) syncItems(ctx context.Context, t *store.RepositoryTarget, d store.ItemSync) (rateLimited bool) {
	repo := t.Repository.FullName
	log := s.log.With("repository", repo)
	record := func(r store.ItemSyncResult) {
		if err := s.store.SetRepositorySync(context.WithoutCancel(ctx), d.ID, r); err != nil {
			log.Error("could not record the sync of issues and pull requests", "error", err)
		}
	}
	fail := func(err error) bool {
		var apiErr *gh.APIError
		if errors.As(err, &apiErr) && apiErr.RateLimited {
			at := apiErr.RetryAt
			if at.IsZero() {
				at = time.Now().Add(itemRateLimitWait)
			}
			if latest := time.Now().Add(time.Hour); at.After(latest) {
				at = latest
			}
			log.Warn("GitHub rate limited reading issues and pull requests", "retry_at", at)
			record(store.ItemSyncResult{RetryAt: &at, Error: "GitHub rate limited the token; reading again at " + at.Format("15:04 MST")})
			return true
		}
		log.Warn("could not read issues and pull requests", "error", err)
		record(store.ItemSyncResult{Error: itemSyncProblem(err, t)})
		return false
	}
	// failSaving records that what was read could not be stored. That is the
	// server's problem, not GitHub's, and the log has the cause.
	failSaving := func(err error) bool {
		log.Error("could not store issues and pull requests", "error", err)
		record(store.ItemSyncResult{Error: "the server could not store what it read from GitHub"})
		return false
	}

	api, err := s.repoAPI(ctx, t, itemPermissions)
	if err != nil {
		var apiErr *gh.APIError
		if !errors.As(err, &apiErr) {
			// Nothing was asked of GitHub: the stored credentials did not open.
			log.Warn("could not use the connection's credentials", "error", err)
			record(store.ItemSyncResult{Error: "the server could not use the credentials of " + t.Connection.Slug})
			return false
		}
		return fail(err)
	}
	start := time.Now()
	full := d.Cursor == nil || d.FullAt == nil || start.Sub(*d.FullAt) > itemFullInterval
	since := start.Add(-itemHistory)
	if d.Cursor != nil && d.Cursor.After(since) {
		since = d.Cursor.Add(-itemCursorSkew)
	}
	var notes []string
	for _, pull := range []bool{false, true} {
		kind := store.ItemIssue
		if pull {
			kind = store.ItemPull
		}
		if full {
			list, err := api.ListItems(ctx, repo, pull, true, time.Time{}, itemMaxPages)
			if err != nil {
				return fail(err)
			}
			if err := s.store.UpsertItems(ctx, t.Repository.OrgID, t.Repository.ID, storeItems(list.Items)); err != nil {
				return failSaving(err)
			}
			if list.Truncated {
				notes = append(notes, fmt.Sprintf("only the %d most recently updated open %s were read", len(list.Items), kindNoun(pull)))
			} else {
				numbers := make([]int, 0, len(list.Items))
				for _, it := range list.Items {
					numbers = append(numbers, it.Number)
				}
				if err := s.store.ForgetOpenItemsExcept(ctx, t.Repository.ID, kind, numbers); err != nil {
					return failSaving(err)
				}
			}
		}
		list, err := api.ListItems(ctx, repo, pull, false, since, itemMaxPages)
		if err != nil {
			return fail(err)
		}
		if err := s.store.UpsertItems(ctx, t.Repository.OrgID, t.Repository.ID, storeItems(list.Items)); err != nil {
			return failSaving(err)
		}
		if list.Truncated {
			notes = append(notes, "some "+kindNoun(pull)+" updated a while ago were not read")
		}
	}
	if err := s.store.ForgetClosedItemsBefore(ctx, t.Repository.ID, start.Add(-itemHistory)); err != nil {
		return failSaving(err)
	}
	r := store.ItemSyncResult{Cursor: &start, Error: strings.Join(notes, "; ")}
	if full {
		r.FullAt = &start
	}
	record(r)
	return false
}

func kindNoun(pull bool) string {
	if pull {
		return "pull requests"
	}
	return "issues"
}

// itemSyncProblem says why a repository's items could not be read, for the
// people looking at the copy.
func itemSyncProblem(err error, t *store.RepositoryTarget) string {
	var apiErr *gh.APIError
	if !errors.As(err, &apiErr) {
		var netErr net.Error
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return "reading from GitHub took too long"
		case errors.As(err, &netErr):
			return "GitHub could not be reached"
		case errors.As(err, &syntaxErr), errors.As(err, &typeErr):
			return "GitHub's answer could not be read"
		}
		return "the server could not read from GitHub"
	}
	switch apiErr.Status {
	case http.StatusUnauthorized:
		return "GitHub no longer accepts the credentials of " + t.Connection.Slug
	case http.StatusNotFound:
		return t.Connection.Slug + " can no longer see this repository"
	case http.StatusForbidden:
		return "GitHub refused: " + apiErr.Message
	}
	return fmt.Sprintf("GitHub answered %d: %s", apiErr.Status, apiErr.Message)
}

// storeItems turns what GitHub said into what is stored, with the review
// state worked out.
func storeItems(in []gh.Item) []*store.Item {
	out := make([]*store.Item, 0, len(in))
	for _, g := range in {
		it := &store.Item{
			Kind: store.ItemIssue, Number: g.Number, Title: g.Title, HTMLURL: g.URL,
			State: strings.ToLower(g.State), StateReason: g.StateReason, Draft: g.Draft,
			Author: g.Author, Assignees: g.Assignees, Milestone: g.Milestone, Comments: g.Comments,
			CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt, ClosedAt: g.ClosedAt, MergedAt: g.MergedAt,
			RequestedReviewers: g.RequestedReviewers, RequestedTeams: g.RequestedTeams,
			ReviewDecision: g.ReviewDecision, Checks: g.Checks, Mergeable: g.Mergeable,
			Additions: g.Additions, Deletions: g.Deletions, HeadRef: g.HeadRef, BaseRef: g.BaseRef,
		}
		if g.Pull {
			it.Kind = store.ItemPull
		}
		for _, l := range g.Labels {
			it.Labels = append(it.Labels, store.ItemLabel{Name: l.Name, Color: l.Color})
		}
		for _, r := range g.Reviews {
			it.Reviews = append(it.Reviews, store.ItemReview{Login: r.Login, State: r.State, SubmittedAt: r.SubmittedAt})
		}
		it.ReviewState = reviewState(it)
		out = append(out, it)
	}
	return out
}

// Review states, as stored.
const (
	reviewDraft            = "draft"
	reviewBlocked          = "blocked"
	reviewChangesRequested = "changes_requested"
	reviewNeeded           = "needs_review"
	reviewApproved         = "approved"
	reviewReady            = "ready"
)

// reviewState works out where an open pull request stands from its reviews
// and labels together. Repositories run by Prow approve with labels: lgtm from
// a reviewer and approved from an approver, both needed to merge, and Prow
// pays no attention to GitHub reviews. Elsewhere GitHub's reviews and its
// review decision are what count.
func reviewState(it *store.Item) string {
	if it.Kind != store.ItemPull || it.State != store.ItemOpen {
		return ""
	}
	if it.Draft || it.HasLabel("do-not-merge/work-in-progress") {
		return reviewDraft
	}
	for _, l := range it.Labels {
		if strings.HasPrefix(l.Name, "do-not-merge/") || l.Name == "needs-rebase" {
			return reviewBlocked
		}
	}
	failing := it.Checks == "FAILURE" || it.Checks == "ERROR"
	lgtm, approved := it.HasLabel("lgtm"), it.HasLabel("approved")
	if lgtm && approved {
		if failing {
			return reviewApproved
		}
		return reviewReady
	}
	approvals := 0
	for _, r := range it.Reviews {
		switch r.State {
		case "CHANGES_REQUESTED":
			return reviewChangesRequested
		case "APPROVED":
			approvals++
		}
	}
	switch it.ReviewDecision {
	case "CHANGES_REQUESTED":
		return reviewChangesRequested
	case "APPROVED":
		if failing {
			return reviewApproved
		}
		return reviewReady
	}
	if lgtm || approved || approvals > 0 {
		return reviewApproved
	}
	return reviewNeeded
}

// ---- API ----

type trackerService struct {
	farosv1.UnimplementedTrackerServiceServer
	s *Server
}

func itemKindStore(k farosv1.ItemKind) (string, error) {
	switch k {
	case farosv1.ItemKind_ITEM_KIND_ISSUE:
		return store.ItemIssue, nil
	case farosv1.ItemKind_ITEM_KIND_PULL_REQUEST:
		return store.ItemPull, nil
	}
	return "", status.Error(codes.InvalidArgument, "kind must be ITEM_KIND_ISSUE or ITEM_KIND_PULL_REQUEST")
}

var itemStatePB = map[string]farosv1.ItemState{
	store.ItemOpen:   farosv1.ItemState_ITEM_STATE_OPEN,
	store.ItemClosed: farosv1.ItemState_ITEM_STATE_CLOSED,
	store.ItemMerged: farosv1.ItemState_ITEM_STATE_MERGED,
}

var reviewStatePB = map[string]farosv1.ReviewState{
	reviewDraft:            farosv1.ReviewState_REVIEW_STATE_DRAFT,
	reviewBlocked:          farosv1.ReviewState_REVIEW_STATE_BLOCKED,
	reviewChangesRequested: farosv1.ReviewState_REVIEW_STATE_CHANGES_REQUESTED,
	reviewNeeded:           farosv1.ReviewState_REVIEW_STATE_NEEDS_REVIEW,
	reviewApproved:         farosv1.ReviewState_REVIEW_STATE_APPROVED,
	reviewReady:            farosv1.ReviewState_REVIEW_STATE_READY,
}

func itemPB(it *store.Item) *farosv1.Item {
	kind := farosv1.ItemKind_ITEM_KIND_ISSUE
	if it.Kind == store.ItemPull {
		kind = farosv1.ItemKind_ITEM_KIND_PULL_REQUEST
	}
	pb := &farosv1.Item{
		Id: it.ID, RepositoryId: it.RepositoryID, Repository: it.RepositoryName, Kind: kind,
		Number: int32(it.Number), Title: it.Title, HtmlUrl: it.HTMLURL, State: itemStatePB[it.State],
		StateReason: it.StateReason, Draft: it.Draft, Author: it.Author, Assignees: it.Assignees,
		Milestone: it.Milestone, Comments: int32(it.Comments), CreatedAt: ts(it.CreatedAt), UpdatedAt: ts(it.UpdatedAt),
		ClosedAt: tsPtr(it.ClosedAt), MergedAt: tsPtr(it.MergedAt),
		RequestedReviewers: it.RequestedReviewers, RequestedTeams: it.RequestedTeams,
		ReviewDecision: it.ReviewDecision, ReviewState: reviewStatePB[it.ReviewState], Checks: it.Checks,
		Mergeable: it.Mergeable, Additions: int32(it.Additions), Deletions: int32(it.Deletions),
		HeadRef: it.HeadRef, BaseRef: it.BaseRef,
	}
	for _, l := range it.Labels {
		pb.Labels = append(pb.Labels, &farosv1.ItemLabel{Name: l.Name, Color: l.Color})
	}
	for _, r := range it.Reviews {
		pb.Reviews = append(pb.Reviews, &farosv1.ItemReview{Login: r.Login, State: r.State, SubmittedAt: ts(r.SubmittedAt)})
	}
	return pb
}

func (t *trackerService) ListItems(ctx context.Context, req *farosv1.ListItemsRequest) (*farosv1.ListItemsResponse, error) {
	org, err := t.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	kind, err := itemKindStore(req.GetKind())
	if err != nil {
		return nil, err
	}
	q := store.ItemQuery{Kind: kind, RepositoryIDs: req.GetRepositoryIds(), Limit: itemListLimit + 1}
	for _, st := range req.GetStates() {
		for name, pb := range itemStatePB {
			if pb == st {
				q.States = append(q.States, name)
			}
		}
	}
	items, err := t.s.store.ListItems(ctx, org.ID, q)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListItemsResponse{}
	if len(items) > itemListLimit {
		items, resp.Truncated = items[:itemListLimit], true
	}
	for _, it := range items {
		resp.Items = append(resp.Items, itemPB(it))
	}
	repos, err := t.s.store.ListRepositories(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		if r.ItemsTracked {
			resp.Repositories = append(resp.Repositories, &farosv1.TrackedRepository{
				Id: r.ID, FullName: r.FullName, HtmlUrl: r.HTMLURL, SyncedAt: tsPtr(r.ItemsSyncedAt), SyncError: r.ItemsSyncError,
			})
		}
	}
	resp.ViewerLogins, err = t.s.viewerLogins(ctx)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// viewerLogins returns the names the caller goes by at the code provider: the
// logins of the identities they sign in with, and their login here.
func (s *Server) viewerLogins(ctx context.Context) ([]string, error) {
	u := currentUser(ctx)
	if u == nil {
		return nil, nil
	}
	ids, err := s.store.Identities(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var logins []string
	add := func(l string) {
		if l != "" && !seen[strings.ToLower(l)] {
			seen[strings.ToLower(l)] = true
			logins = append(logins, l)
		}
	}
	for _, id := range ids {
		add(id.Login)
	}
	add(u.Login)
	return logins, nil
}

func (t *trackerService) SyncItems(ctx context.Context, req *farosv1.SyncItemsRequest) (*farosv1.SyncItemsResponse, error) {
	org, err := t.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	if err := t.s.store.RequestItemSync(ctx, org.ID, req.GetRepositoryIds()); err != nil {
		return nil, err
	}
	return &farosv1.SyncItemsResponse{}, nil
}

func savedViewPage(p farosv1.SavedViewPage) (string, error) {
	switch p {
	case farosv1.SavedViewPage_SAVED_VIEW_PAGE_ISSUES:
		return "issues", nil
	case farosv1.SavedViewPage_SAVED_VIEW_PAGE_PULL_REQUESTS:
		return "pulls", nil
	}
	return "", status.Error(codes.InvalidArgument, "page must be SAVED_VIEW_PAGE_ISSUES or SAVED_VIEW_PAGE_PULL_REQUESTS")
}

func savedViewPB(v *store.SavedView) *farosv1.SavedView {
	page := farosv1.SavedViewPage_SAVED_VIEW_PAGE_ISSUES
	if v.Page == "pulls" {
		page = farosv1.SavedViewPage_SAVED_VIEW_PAGE_PULL_REQUESTS
	}
	return &farosv1.SavedView{Id: v.ID, Page: page, Name: v.Name, Query: v.Query, Pinned: v.Pinned, CreatedAt: ts(v.CreatedAt)}
}

// viewer returns the org and the signed-in person a saved view belongs to.
func (t *trackerService) viewer(ctx context.Context, slug string) (*store.Org, *store.User, error) {
	org, err := t.s.orgAccess(ctx, slug, store.RoleMember)
	if err != nil {
		return nil, nil, err
	}
	u := currentUser(ctx)
	if u == nil {
		// API tokens act for an organization, not for a person.
		return nil, nil, status.Error(codes.FailedPrecondition, "saved views belong to a person; sign in to use them")
	}
	return org, u, nil
}

const maxViewName = 60

func checkViewName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", status.Error(codes.InvalidArgument, "a view needs a name")
	}
	if len([]rune(name)) > maxViewName {
		return "", status.Errorf(codes.InvalidArgument, "a view's name is at most %d characters", maxViewName)
	}
	return name, nil
}

func (t *trackerService) ListSavedViews(ctx context.Context, req *farosv1.ListSavedViewsRequest) (*farosv1.ListSavedViewsResponse, error) {
	org, u, err := t.viewer(ctx, req.GetOrg())
	if err != nil {
		return nil, err
	}
	views, err := t.s.store.ListSavedViews(ctx, org.ID, u.ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListSavedViewsResponse{}
	for _, v := range views {
		resp.Views = append(resp.Views, savedViewPB(v))
	}
	return resp, nil
}

func (t *trackerService) CreateSavedView(ctx context.Context, req *farosv1.CreateSavedViewRequest) (*farosv1.SavedView, error) {
	org, u, err := t.viewer(ctx, req.GetOrg())
	if err != nil {
		return nil, err
	}
	page, err := savedViewPage(req.GetPage())
	if err != nil {
		return nil, err
	}
	name, err := checkViewName(req.GetName())
	if err != nil {
		return nil, err
	}
	v, err := t.s.store.CreateSavedView(ctx, &store.SavedView{
		OrgID: org.ID, UserID: u.ID, Page: page, Name: name, Query: strings.TrimPrefix(req.GetQuery(), "?"), Pinned: req.GetPinned(),
	})
	if err != nil {
		return nil, err
	}
	return savedViewPB(v), nil
}

func (t *trackerService) UpdateSavedView(ctx context.Context, req *farosv1.UpdateSavedViewRequest) (*farosv1.SavedView, error) {
	org, u, err := t.viewer(ctx, req.GetOrg())
	if err != nil {
		return nil, err
	}
	var name, query *string
	if req.Name != nil {
		n, err := checkViewName(req.GetName())
		if err != nil {
			return nil, err
		}
		name = &n
	}
	if req.Query != nil {
		q := strings.TrimPrefix(req.GetQuery(), "?")
		query = &q
	}
	v, err := t.s.store.UpdateSavedView(ctx, org.ID, u.ID, req.GetId(), name, query, req.Pinned)
	if err != nil {
		return nil, err
	}
	return savedViewPB(v), nil
}

func (t *trackerService) DeleteSavedView(ctx context.Context, req *farosv1.DeleteSavedViewRequest) (*farosv1.DeleteSavedViewResponse, error) {
	org, u, err := t.viewer(ctx, req.GetOrg())
	if err != nil {
		return nil, err
	}
	if err := t.s.store.DeleteSavedView(ctx, org.ID, u.ID, req.GetId()); err != nil {
		return nil, err
	}
	return &farosv1.DeleteSavedViewResponse{}, nil
}
