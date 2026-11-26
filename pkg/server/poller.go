package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	gh "github.com/railgrid/reagent/pkg/codeprovider/github"
	"github.com/railgrid/reagent/pkg/store"
)

// GitHub sends webhooks to an app for the repositories it is installed on. A
// GitHub user connection has no such thing, so the server asks instead: every
// repository added by hand has its conversation comments read at the interval
// set on its connection, a minute by default, looking for review commands.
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
// poll and acts on the review commands among them. It reports whether GitHub
// rate limited the connection's token.
func (s *Server) pollRepository(ctx context.Context, p store.RepositoryPoll) (rateLimited bool) {
	t, err := s.store.RepositoryTarget(ctx, p.OrgID, p.ID)
	if err != nil {
		// Removed since it was claimed.
		return false
	}
	log := s.log.With("repository", t.Repository.FullName, "account", t.Connection.Slug)
	// record keeps the poll's outcome. The cursor only moves forward, so a
	// failed poll is retried from where the last good one ended.
	record := func(cursor time.Time, etag, problem string) {
		if err := s.store.SetRepositoryPoll(context.WithoutCancel(ctx), p.ID, cursor, etag, problem); err != nil {
			log.Error("could not record the poll", "error", err)
		}
	}

	api, err := s.repoAPI(ctx, t, nil)
	if err != nil {
		log.Warn("poll failed", "error", err)
		record(p.Cursor, p.ETag, "the server could not read the connection's token")
		return false
	}
	comments, etag, err := api.ListCommentsSince(ctx, t.Repository.FullName, p.Cursor, p.ETag)
	if errors.Is(err, gh.ErrNotModified) {
		if t.Repository.PollError != "" {
			record(p.Cursor, p.ETag, "")
		}
		return false
	}
	var apiErr *gh.APIError
	if errors.As(err, &apiErr) && apiErr.RateLimited {
		record(p.Cursor, p.ETag, s.slowDown(ctx, t.Connection, apiErr))
		return true
	}
	if err != nil {
		log.Warn("poll failed", "error", err)
		record(p.Cursor, p.ETag, pollProblem(err, t))
		return false
	}

	cursor := p.Cursor
	for i := range comments {
		c := &comments[i]
		if c.UpdatedAt.After(cursor) {
			cursor = c.UpdatedAt
		}
		s.handlePolledComment(ctx, t, api, c)
	}
	if !cursor.Equal(p.Cursor) {
		// The ETag belongs to the question "what changed since the old
		// cursor"; the next poll asks a different one.
		etag = ""
	}
	record(cursor, etag, "")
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
// request, and records what was done with it the way a webhook delivery is
// recorded. Comments that are not commands leave no trace.
func (s *Server) handlePolledComment(ctx context.Context, t *store.RepositoryTarget, api *gh.API, c *gh.Comment) {
	conn := t.Connection
	note, ok := parseCommand(c.Body, conn.Slug)
	number := c.PullNumber()
	if !ok || number == 0 {
		return
	}
	// A poll returns the comments at the cursor again, and an edited comment
	// comes back too. Each is acted on once.
	deliveryID := "comment:" + strconv.FormatInt(c.ID, 10)
	if seen, err := s.store.DeliverySeen(ctx, conn.ID, deliveryID); err != nil || seen {
		return
	}
	d := &store.Delivery{
		ConnectionID: conn.ID, DeliveryID: deliveryID, OrgID: &t.Repository.OrgID,
		Event: "issue_comment", Action: "polled", Repository: t.Repository.FullName,
	}
	label := "pull request #" + strconv.Itoa(number)
	author := "@" + c.User.Login
	switch {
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
			Number: number, Note: note, Author: author, CommentID: c.ID,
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
