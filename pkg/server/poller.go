package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

// GitHub sends webhooks to an app for the repositories it is installed on. A
// GitHub user connection has no such thing, so the server asks instead: every
// repository added by hand has its comments read at the interval set on its
// connection, a minute by default: the conversation comments for review
// commands, and the comments on lines of the diff for those and for replies to
// the reviewer's own comments. When the connection names labels that ask for
// a review, the repository's issue events are read too, to see who put one on
// a pull request.
//
// Every poll that finds something new is a request against the rate limit of
// the connection's token, which the account shares with everything else that
// uses it. When GitHub says the limit is reached, the server waits until
// GitHub says it lifts and from then on polls that connection half as often.
// It does that each time, so the interval it ends up with is the first that
// held, and the UI offers it as the connection's new setting.
//
// The repository's comments are polled, not the account's notifications,
// because GitHub does not notify an account of its own comments: a person
// reviewing through their own account could never ask for a review.
const (
	// pollTick is how often the server looks for repositories that are due.
	pollTick = 10 * time.Second
	// pollBatch bounds how many repositories one tick takes.
	pollBatch = 25
	// pollTimeout bounds the work for one repository.
	pollTimeout = 45 * time.Second
)

// runRepositoryPoller polls repositories added by hand until ctx ends.
func (s *Server) runRepositoryPoller(ctx context.Context) {
	ticker := time.NewTicker(pollTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s.pollDueRepositories(ctx)
	}
}

// pollDueRepositories polls every repository that is due, once.
func (s *Server) pollDueRepositories(ctx context.Context) {
	due, err := s.store.ClaimRepositoriesToPoll(ctx, pollBatch)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("could not look up repositories to poll", "error", err)
		}
		return
	}
	// A rate limit is the token's, not the repository's: once one poll runs
	// into it, the connection's other repositories would too.
	limited := map[string]bool{}
	for _, p := range due {
		if ctx.Err() != nil {
			return
		}
		if limited[p.ConnectionID] {
			continue
		}
		pollCtx, cancel := context.WithTimeout(ctx, pollTimeout)
		if s.pollRepository(pollCtx, p) {
			limited[p.ConnectionID] = true
		}
		cancel()
	}
}

// pollRepository reads the comments of one repository written since the last
// poll and acts on the review commands and the replies to the reviewer among
// them, and on the labels applied since that ask for a review. It reports
// whether GitHub rate limited the connection's token.
func (s *Server) pollRepository(ctx context.Context, p store.RepositoryPoll) (rateLimited bool) {
	t, err := s.store.RepositoryTarget(ctx, p.OrgID, p.ID)
	if err != nil {
		// Removed since it was claimed.
		return false
	}
	log := s.log.With("repository", t.Repository.FullName, "account", t.Connection.Slug)
	// record keeps the poll's outcome. The cursors only move forward, so a
	// failed poll is retried from where the last good one ended.
	record := func(next store.RepositoryPoll, problem string) {
		if err := s.store.SetRepositoryPoll(context.WithoutCancel(ctx), next, problem); err != nil {
			log.Error("could not record the poll", "error", err)
		}
	}
	// unchanged records a poll that read nothing new.
	unchanged := func(problem string) { record(p, problem) }

	api, err := s.repoAPI(ctx, t, nil)
	if err != nil {
		log.Warn("poll failed", "error", err)
		unchanged("the server could not read the connection's token")
		return false
	}
	// failed handles a list that could not be read, which ends the poll.
	failed := func(err error) (rateLimited bool) {
		var apiErr *gh.APIError
		if errors.As(err, &apiErr) && apiErr.RateLimited {
			unchanged(s.slowDown(ctx, t.Connection, apiErr))
			return true
		}
		log.Warn("poll failed", "error", err)
		unchanged(pollProblem(err, t))
		return false
	}
	// Two lists share one cursor: the comments on the conversation and the
	// comments on lines of the diff. Nothing is acted on unless everything
	// was read, so the cursor never passes a comment that was not seen.
	lists := []struct {
		onLine   bool
		etag     string
		comments []gh.Comment
		read     func(context.Context, string, time.Time, string) ([]gh.Comment, string, error)
	}{
		{etag: p.ETag, read: api.ListCommentsSince},
		{onLine: true, etag: p.ReviewETag, read: api.ListReviewCommentsSince},
	}
	changed := false
	for i := range lists {
		l := &lists[i]
		comments, etag, err := l.read(ctx, t.Repository.FullName, p.Cursor, l.etag)
		if errors.Is(err, gh.ErrNotModified) {
			continue
		}
		if err != nil {
			return failed(err)
		}
		l.comments, l.etag, changed = comments, etag, true
	}
	next := p
	var events []gh.IssueEvent
	if len(t.Connection.TriggerLabels) > 0 {
		var etag string
		events, etag, err = api.ListIssueEventsSince(ctx, t.Repository.FullName, p.EventCursor, p.EventETag)
		switch {
		case errors.Is(err, gh.ErrNotModified):
		case err != nil:
			return failed(err)
		default:
			next.EventETag, changed = etag, true
		}
	}
	if !changed {
		if t.Repository.PollError != "" {
			unchanged("")
		}
		return false
	}

	for i := range lists {
		for j := range lists[i].comments {
			c := &lists[i].comments[j]
			if c.UpdatedAt.After(next.Cursor) {
				next.Cursor = c.UpdatedAt
			}
			s.handlePolledComment(ctx, t, api, c, lists[i].onLine)
		}
	}
	next.ETag, next.ReviewETag = lists[0].etag, lists[1].etag
	if !next.Cursor.Equal(p.Cursor) {
		// An ETag belongs to the question "what changed since the old
		// cursor"; the next poll asks a different one. The events' does not:
		// they are not asked for by time.
		next.ETag, next.ReviewETag = "", ""
	}
	for i := range events {
		e := &events[i]
		if e.CreatedAt.After(next.EventCursor) {
			next.EventCursor = e.CreatedAt
		}
		s.handlePolledEvent(ctx, t, api, e)
	}
	record(next, "")
	return false
}

// slowDown reacts to GitHub rate limiting a connection's token: polling stops
// until GitHub says the limit lifts and then goes on half as often. It returns
// what to say on the repository whose poll ran into the limit.
func (s *Server) slowDown(ctx context.Context, conn *store.Connection, apiErr *gh.APIError) string {
	var until *time.Time
	if !apiErr.RetryAt.IsZero() {
		// GitHub's hourly limit resets within the hour. A time further away
		// than that is not believed, so a bad header cannot stop polling for good.
		at := apiErr.RetryAt
		if latest := time.Now().Add(time.Hour); at.After(latest) {
			at = latest
		}
		until = &at
	}
	const problem = "GitHub rate limited the account's token; polling was slowed down"
	updated, err := s.store.SlowConnectionPolling(context.WithoutCancel(ctx), conn.ID, until, maxPollBackoffSeconds)
	if err != nil {
		s.log.Error("could not slow down polling after a rate limit", "account", conn.Slug, "error", err)
		return problem
	}
	s.log.Warn("GitHub rate limited a connection's token; polling slowed down", "account", conn.Slug,
		"interval_seconds", updated.EffectivePollSeconds(), "paused_until", updated.PollPausedUntil, "github", apiErr.Message)
	return problem
}

// pollProblem says why a repository could not be polled, for the person who
// added it.
func pollProblem(err error, t *store.RepositoryTarget) string {
	var apiErr *gh.APIError
	if !errors.As(err, &apiErr) {
		return "GitHub could not be reached"
	}
	switch apiErr.Status {
	case http.StatusUnauthorized:
		return "GitHub no longer accepts the token of " + t.Connection.Slug + "; replace it on the connection"
	case http.StatusNotFound:
		return t.Connection.Slug + " can no longer see this repository"
	case http.StatusForbidden, http.StatusTooManyRequests:
		return "GitHub refused the request: " + apiErr.Message
	}
	return fmt.Sprintf("GitHub answered %d: %s", apiErr.Status, apiErr.Message)
}

// handlePolledComment acts on one comment if it is a review command on a pull
// request, or something said to the reviewer (see queueSaid), and records what
// was done with it the way a webhook delivery is recorded. Other comments
// leave no trace. onLine says the comment is on a line of the diff rather than on
// the conversation.
func (s *Server) handlePolledComment(ctx context.Context, t *store.RepositoryTarget, api *gh.API, c *gh.Comment, onLine bool) {
	conn := t.Connection
	note, ok := parseCommand(c.Body, conn.Slug)
	number := c.PullNumber()
	if number == 0 {
		return
	}
	// A poll returns the comments at the cursor again, and an edited comment
	// comes back too. Each is acted on once. The two kinds of comment are
	// numbered apart.
	deliveryID, event := "comment:"+strconv.FormatInt(c.ID, 10), "issue_comment"
	if onLine {
		deliveryID, event = "review_comment:"+strconv.FormatInt(c.ID, 10), "pull_request_review_comment"
	}
	if seen, err := s.store.DeliverySeen(ctx, conn.ID, deliveryID); err != nil || seen {
		return
	}
	d := &store.Delivery{
		ConnectionID: conn.ID, DeliveryID: deliveryID, OrgID: &t.Repository.OrgID,
		Event: event, Action: "polled", Repository: t.Repository.FullName,
	}
	label := "pull request #" + strconv.Itoa(number)
	author := "@" + c.User.Login
	switch {
	case !ok:
		ours, status, detail, err := s.queueSaid(ctx, t, said{
			Number: number, Comment: c, OnLine: onLine,
			API: func(context.Context) (*gh.API, error) { return api, nil },
		})
		if err != nil {
			s.log.Error("could not act on a comment for the reviewer", "repository", t.Repository.FullName, "pr", number, "error", err)
			status, detail = store.DeliveryFailed, label+": could not act on the comment"
		} else if !ours {
			// People talking to each other.
			return
		}
		d.Status, d.Detail = status, detail
	case c.User.Type == "Bot" || c.User.Login == "":
		d.Status, d.Detail = store.DeliveryIgnored, label+": "+reviewCommand+" from a bot is not acted on"
	case !mayTrigger(conn, c.User.Login):
		// A review runs the pull request's code on a runner and is posted
		// under the account's name, so only people named on the connection
		// may ask for one.
		d.Status = store.DeliveryIgnored
		d.Detail = fmt.Sprintf("%s: %s is not among the people who may ask %s for reviews", label, author, conn.Slug)
	default:
		status, detail, err := s.queueCommand(ctx, t, api, reviewCommandRequest{
			Number: number, Note: note, Author: author, CommentID: c.ID, ReviewComment: onLine,
		})
		if err != nil {
			s.log.Error("could not queue a review asked for in a comment",
				"repository", t.Repository.FullName, "pr", number, "error", err)
			status, detail = store.DeliveryFailed, label+": could not queue the review"
		}
		d.Status, d.Detail = status, detail
	}
	if err := s.store.RecordDelivery(ctx, d); err != nil && !errors.Is(err, store.ErrConflict) {
		s.log.Error("could not record a polled comment", "delivery", deliveryID, "error", err)
	}
}

// handlePolledEvent acts on one of a repository's issue events if it is a
// label that asks for a review being put on a pull request, and records what
// was done with it. Other events leave no trace.
//
// Applying the label is the request, not the pull request carrying it: a push
// to a labelled pull request starts nothing, and applying it again asks again.
func (s *Server) handlePolledEvent(ctx context.Context, t *store.RepositoryTarget, api *gh.API, e *gh.IssueEvent) {
	conn := t.Connection
	if e.Event != "labeled" || e.Issue.PullRequest == nil || !hasLabel(conn.TriggerLabels, e.Label.Name) {
		return
	}
	// A poll returns the events at the cursor again.
	deliveryID := "labeled:" + strconv.FormatInt(e.ID, 10)
	if seen, err := s.store.DeliverySeen(ctx, conn.ID, deliveryID); err != nil || seen {
		return
	}
	d := &store.Delivery{
		ConnectionID: conn.ID, DeliveryID: deliveryID, OrgID: &t.Repository.OrgID,
		Event: "pull_request", Action: "labeled", Repository: t.Repository.FullName,
	}
	label, author := "pull request #"+strconv.Itoa(e.Issue.Number), "@"+e.Actor.Login
	if !mayTrigger(conn, e.Actor.Login) {
		// As for a command: a review runs the pull request's code and is
		// posted under the account's name. Where a bot applies labels for
		// people, the bot is who has to be named.
		d.Status = store.DeliveryIgnored
		d.Detail = fmt.Sprintf("%s: %s applied the label %q but is not among the people who may ask %s for reviews",
			label, author, e.Label.Name, conn.Slug)
	} else {
		var err error
		d.Status, d.Detail, err = s.queueCommand(ctx, t, api, reviewCommandRequest{
			Number: e.Issue.Number, Author: author, Label: e.Label.Name,
		})
		if err != nil {
			s.log.Error("could not queue a review asked for with a label",
				"repository", t.Repository.FullName, "pr", e.Issue.Number, "error", err)
			d.Status, d.Detail = store.DeliveryFailed, label+": could not queue the review"
		}
	}
	if err := s.store.RecordDelivery(ctx, d); err != nil && !errors.Is(err, store.ErrConflict) {
		s.log.Error("could not record a polled label", "delivery", deliveryID, "error", err)
	}
}
