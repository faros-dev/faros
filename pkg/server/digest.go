package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	gh "github.com/railgrid/reagent/pkg/codeprovider/github"
	"github.com/railgrid/reagent/pkg/store"
)

// A digest tells a person what needs them in the repositories it names. On
// its schedule the server reads what happened there since the digest's
// cursor, derives the events that concern the person, and queues a run whose
// harness turns them into a message; see DESIGN.md, Digests. This file is the
// schedule and the reading. The prompt and the message are in
// digestprompt.go, the webhook in digestdeliver.go, the API in
// digestservice.go.
const (
	// digestTick is how often the server looks for digests that are due.
	digestTick = 30 * time.Second
	// digestBatch bounds how many digests one tick takes.
	digestBatch = 10
	// digestLease is how long a claimed digest is left alone by other
	// replicas, and the ceiling for one look.
	digestLease = 3 * time.Minute
	// digestMaxEvents bounds what one run is given; the oldest are dropped.
	digestMaxEvents = 100
	// digestMaxLookups bounds, per repository and look, the requests made
	// beyond the lists: reviews, checks, the comments of one issue.
	digestMaxLookups = 40
	// digestExcerpt bounds a comment's excerpt in an event.
	digestExcerpt = 240
	// digestRetryAfterLimit is how long a rate-limited digest waits when
	// GitHub does not say.
	digestRetryAfterLimit = 15 * time.Minute
	// digestMaxRepositories bounds a digest's list.
	digestMaxRepositories = 50
)

// Kinds of event a digest tells about. The first eight are things that
// happened, told once; waiting and stale are states, told again while they
// hold.
const (
	eventOpened           = "opened"
	eventReviewRequested  = "review_requested"
	eventMentioned        = "mentioned"
	eventAssigned         = "assigned"
	eventReplied          = "replied"
	eventPushed           = "pushed"
	eventChecksFailed     = "checks_failed"
	eventChangesRequested = "changes_requested"
	eventWaiting          = "waiting"
	eventStale            = "stale"
	// itemMemory is not an event but what the server remembers about a pull
	// request or issue between looks; see targetMemory.
	itemMemory = "memory"
)

// digestEvent is one thing a digest may tell about, as the harness sees it.
type digestEvent struct {
	// Key names the event; the harness answers with it. A thing that
	// happened is keyed so that it is never derived twice (by comment ID or
	// commit), a state by the pull request alone.
	Key        string `json:"key"`
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	// Issue says the number is an issue, not a pull request.
	Issue bool   `json:"issue,omitempty"`
	Title string `json:"title"`
	URL   string `json:"url"`
	// Author is who opened the pull request or issue.
	Author string `json:"author,omitempty"`
	// By is who did the thing: commented, asked for changes.
	By []string `json:"by,omitempty"`
	// At is when it happened; for a state, now.
	At time.Time `json:"at"`
	// Since is when a state began.
	Since *time.Time `json:"since,omitempty"`
	// Detail is an excerpt of what was said, the checks that failed, or a
	// word on the state.
	Detail string   `json:"detail,omitempty"`
	Draft  bool     `json:"draft,omitempty"`
	Labels []string `json:"labels,omitempty"`
	// Repeat marks a state that the digest said before, at LastSaid.
	Repeat   bool       `json:"repeat,omitempty"`
	LastSaid *time.Time `json:"last_said,omitempty"`
}

// targetMemory is what the server remembers about one pull request or issue
// between looks. It is kept as a digest item of kind itemMemory.
type targetMemory struct {
	// Head is the pull request's head commit when last seen, HeadAt when
	// that head was first seen (the opening for the first).
	Head   string    `json:"head,omitempty"`
	HeadAt time.Time `json:"head_at"`
	// Reviewed says someone other than the author reviewed the head or an
	// earlier one; ReviewedByMe that the login did.
	Reviewed     bool `json:"reviewed,omitempty"`
	ReviewedByMe bool `json:"reviewed_by_me,omitempty"`
	// Participant says the login wrote in the thread. ParticipantChecked
	// says the thread's earlier comments were read to find out.
	Participant        bool `json:"participant,omitempty"`
	ParticipantChecked bool `json:"participant_checked,omitempty"`
	// ChecksHead is the head whose checks were last read, ChecksState what
	// they said: pending, passed or failed.
	ChecksHead  string `json:"checks_head,omitempty"`
	ChecksState string `json:"checks_state,omitempty"`
}

// digestTarget names one pull request or issue.
type digestTarget struct {
	Repository string
	Number     int
}

func (t digestTarget) String() string { return fmt.Sprintf("%s#%d", t.Repository, t.Number) }

// digestLook is what one look at a digest's repositories found.
type digestLook struct {
	Events []digestEvent
	// Dropped is how many events were left out for the bound.
	Dropped int
	// Cursor is how far was read: the time the look started, or earlier
	// when a list was longer than the look reads.
	Cursor time.Time
	// Notes are things the message should say about the look itself, such
	// as a list that was cut short.
	Notes []string
	// Memory is what to remember once the message is sent, and Forget which
	// targets are closed.
	Memory []store.DigestItem
	Forget []digestTarget
}

// digestLooker reads one digest's repositories once.
type digestLooker struct {
	d      *store.Digest
	api    *gh.API
	now    time.Time
	log    *slog.Logger
	cursor time.Time
	notes  []string
	items  map[string]store.DigestItem
	memory map[string]*targetMemory
	// titles remembers what to call a memory's target when it is stored.
	titles  map[string]digestEvent
	dirty   map[string]bool
	events  []digestEvent
	forget  []digestTarget
	lookups int
}

// lookAtDigest reads what happened in a digest's repositories since its
// cursor and derives the events that concern its login. items is what the
// digest remembers. It stops at the first repository GitHub refuses, so the
// error is GitHub's.
func lookAtDigest(ctx context.Context, d *store.Digest, api *gh.API, now time.Time, items []store.DigestItem, log *slog.Logger) (*digestLook, error) {
	l := &digestLooker{
		d: d, api: api, now: now, cursor: now, log: log,
		items: map[string]store.DigestItem{}, memory: map[string]*targetMemory{},
		titles: map[string]digestEvent{}, dirty: map[string]bool{},
	}
	for _, it := range items {
		l.items[it.Key] = it
	}
	for _, repo := range d.Repositories {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := l.lookAt(ctx, repo); err != nil {
			return nil, fmt.Errorf("%s: %w", repo.FullName, err)
		}
	}
	look := &digestLook{Cursor: l.cursor, Notes: l.notes, Forget: l.forget}
	// Newest first; what is over the bound is the oldest.
	sort.SliceStable(l.events, func(i, j int) bool {
		if !l.events[i].At.Equal(l.events[j].At) {
			return l.events[i].At.After(l.events[j].At)
		}
		return l.events[i].Key < l.events[j].Key
	})
	if len(l.events) > digestMaxEvents {
		look.Dropped = len(l.events) - digestMaxEvents
		l.events = l.events[:digestMaxEvents]
	}
	look.Events = l.events
	for key := range l.dirty {
		state, err := json.Marshal(l.memory[key])
		if err != nil {
			return nil, err
		}
		t := l.titles[key]
		look.Memory = append(look.Memory, store.DigestItem{
			DigestID: d.ID, OrgID: d.OrgID, Key: key, Kind: itemMemory, Repository: t.Repository,
			Number: int32(t.Number), Title: t.Title, URL: t.URL, State: state,
		})
	}
	sort.Slice(look.Memory, func(i, j int) bool { return look.Memory[i].Key < look.Memory[j].Key })
	return look, nil
}

// lookup takes one of the look's extra requests for this repository, or
// reports that they are used up.
func (l *digestLooker) lookup() bool {
	if l.lookups >= digestMaxLookups {
		return false
	}
	l.lookups++
	return true
}

func memoryKey(t digestTarget) string { return itemMemory + ":" + t.String() }

// memoryOf returns what is remembered about a target, creating it.
func (l *digestLooker) memoryOf(t digestTarget, title, url string) *targetMemory {
	key := memoryKey(t)
	if m := l.memory[key]; m != nil {
		return m
	}
	m := &targetMemory{}
	if it, ok := l.items[key]; ok && len(it.State) > 0 {
		_ = json.Unmarshal(it.State, m)
	}
	l.memory[key] = m
	l.titles[key] = digestEvent{Repository: t.Repository, Number: t.Number, Title: title, URL: url}
	return m
}

// peekMemory is memoryOf without creating anything.
func (l *digestLooker) peekMemory(t digestTarget) *targetMemory {
	key := memoryKey(t)
	if m := l.memory[key]; m != nil {
		return m
	}
	if it, ok := l.items[key]; ok && len(it.State) > 0 {
		m := &targetMemory{}
		if json.Unmarshal(it.State, m) == nil {
			return m
		}
	}
	return nil
}

// remember marks a target's memory as changed.
func (l *digestLooker) remember(t digestTarget) { l.dirty[memoryKey(t)] = true }

// said returns when the digest last said the item with key, or nil.
func (l *digestLooker) said(key string) *time.Time {
	if it, ok := l.items[key]; ok {
		return it.LastSentAt
	}
	return nil
}

func (l *digestLooker) add(e digestEvent) { l.events = append(l.events, e) }

// remind adds a state event when it is due: the first time once firstAfter
// has passed since the state began, then every remind_every.
func (l *digestLooker) remind(kind string, e digestEvent, since time.Time, firstAfter time.Duration) {
	e.Kind = kind
	e.Key = fmt.Sprintf("%s:%s#%d", kind, e.Repository, e.Number)
	e.At = l.now
	e.Since = &since
	every := time.Duration(l.d.RemindEverySeconds) * time.Second
	if last := l.said(e.Key); last != nil {
		if l.now.Sub(*last) < every {
			return
		}
		e.Repeat, e.LastSaid = true, last
	} else if l.now.Sub(since) < firstAfter {
		return
	}
	l.add(e)
}

func sameLogin(a, b string) bool { return a != "" && strings.EqualFold(a, b) }

func hasActor(actors []gh.Actor, login string) bool {
	for _, a := range actors {
		if sameLogin(a.Login, login) {
			return true
		}
	}
	return false
}

// excerpt is the start of a comment, on one line.
func excerpt(body string) string {
	body = strings.Join(strings.Fields(body), " ")
	if len(body) > digestExcerpt {
		body = strings.ToValidUTF8(body[:digestExcerpt], "") + "…"
	}
	return body
}

func labelNames(labels []struct {
	Name string `json:"name"`
}) []string {
	var out []string
	for _, l := range labels {
		out = append(out, l.Name)
	}
	return out
}

// uniqueLogins lists who did something, each once, in order.
func uniqueLogins(comments []gh.Comment) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range comments {
		if !seen[c.User.Login] {
			seen[c.User.Login] = true
			out = append(out, c.User.Login)
		}
	}
	return out
}

// eventFor starts an event about a pull request or issue.
func eventFor(repo string, i *gh.Issue) digestEvent {
	return digestEvent{
		Repository: repo, Number: i.Number, Issue: !i.IsPullRequest(), Title: clip(i.Title, maxTitleInPrompt),
		URL: i.HTMLURL, Author: i.User.Login, Draft: i.Draft, Labels: labelNames(i.Labels),
	}
}

func eventForPull(repo string, pr *gh.PullRequest) digestEvent {
	return digestEvent{
		Repository: repo, Number: pr.Number, Title: clip(pr.Title, maxTitleInPrompt), URL: pr.HTMLURL,
		Author: pr.User.Login, Draft: pr.Draft, Labels: labelNames(pr.Labels),
	}
}

// lookAt reads one repository.
func (l *digestLooker) lookAt(ctx context.Context, repo store.DigestRepository) error {
	login := l.d.Login
	cursor := l.d.CursorAt
	name := repo.FullName
	l.lookups = 0

	issues, truncated, err := l.api.ListIssuesSince(ctx, name, cursor)
	if err != nil {
		return err
	}
	if truncated && len(issues) > 0 {
		// More changed than one look reads. The cursor stops at the last
		// change read, so the rest is read next time instead of skipped.
		last := issues[len(issues)-1].UpdatedAt
		if last.Before(l.cursor) {
			l.cursor = last
		}
		l.notes = append(l.notes, fmt.Sprintf("%s had more changes than one look reads; the rest come next time", name))
	}
	conversation, _, err := l.api.ListCommentsSince(ctx, name, cursor, "")
	if err != nil {
		return err
	}
	onLines, _, err := l.api.ListReviewCommentsSince(ctx, name, cursor, "")
	if err != nil {
		return err
	}
	pulls, truncated, err := l.api.ListOpenPullRequests(ctx, name)
	if err != nil {
		return err
	}
	if truncated {
		l.notes = append(l.notes, fmt.Sprintf("only the first %d open pull requests of %s were read", len(pulls), name))
	}

	byNumber := map[int]*gh.Issue{}
	for i := range issues {
		byNumber[issues[i].Number] = &issues[i]
	}
	openPulls := map[int]*gh.PullRequest{}
	for i := range pulls {
		openPulls[pulls[i].Number] = &pulls[i]
	}
	requested := func(number int) bool {
		pr := openPulls[number]
		return pr != nil && hasActor(pr.RequestedReviewers, login)
	}
	involves := func(i *gh.Issue) bool {
		if sameLogin(i.User.Login, login) || hasActor(i.Assignees, login) || requested(i.Number) || mentionedIn(i.Body, login) {
			return true
		}
		m := l.peekMemory(digestTarget{name, i.Number})
		return m != nil && (m.Participant || m.ReviewedByMe)
	}

	// Opened, and closed.
	for i := range issues {
		is := &issues[i]
		if is.State != "open" {
			l.forget = append(l.forget, digestTarget{name, is.Number})
			continue
		}
		if is.CreatedAt.Before(cursor) || sameLogin(is.User.Login, login) {
			continue
		}
		// Everything opened, when the repository says so; otherwise only
		// what involves the login, and never a bot's doing.
		included := repo.Issues
		if is.IsPullRequest() {
			included = repo.PullRequests
		}
		if included || (!is.User.Bot() && involves(is)) {
			e := eventFor(name, is)
			e.Kind, e.Key, e.At = eventOpened, fmt.Sprintf("%s:%s#%d", eventOpened, name, is.Number), is.CreatedAt
			e.Detail = excerpt(is.Body)
			if requested(is.Number) {
				e.Detail = "you were asked to review it. " + e.Detail
			}
			l.add(e)
		}
	}

	// Comments: mentions, and replies where the login is in the thread.
	var comments []gh.Comment
	for _, c := range append(conversation, onLines...) {
		if !c.CreatedAt.Before(cursor) && c.Number() > 0 {
			comments = append(comments, c)
		}
	}
	sort.SliceStable(comments, func(i, j int) bool { return comments[i].CreatedAt.Before(comments[j].CreatedAt) })
	grouped := map[int][]gh.Comment{}
	var numbers []int
	for _, c := range comments {
		n := c.Number()
		if _, ok := grouped[n]; !ok {
			numbers = append(numbers, n)
		}
		grouped[n] = append(grouped[n], c)
	}
	sort.Ints(numbers)
	for _, n := range numbers {
		is := byNumber[n]
		if is == nil {
			// Updated before the cursor in GitHub's eyes, or not yet listed.
			if !l.lookup() {
				continue
			}
			if is, err = l.api.GetIssue(ctx, name, n); err != nil {
				l.log.Warn("could not read an issue", "repository", name, "number", n, "error", err)
				continue
			}
		}
		if is.State != "open" {
			continue
		}
		target := digestTarget{name, n}
		mem := l.memoryOf(target, is.Title, is.HTMLURL)
		var others, mentioning []gh.Comment
		for _, c := range grouped[n] {
			switch {
			case sameLogin(c.User.Login, login):
				if !mem.Participant {
					mem.Participant = true
					l.remember(target)
				}
				if c.ReviewID != 0 && !mem.ReviewedByMe {
					mem.ReviewedByMe = true
					l.remember(target)
				}
			case (gh.Actor{Login: c.User.Login, Type: c.User.Type}).Bot():
			default:
				others = append(others, c)
				if mentionedIn(c.Body, login) {
					mentioning = append(mentioning, c)
				}
			}
		}
		if len(others) == 0 {
			continue
		}
		last := others[len(others)-1]
		if len(mentioning) > 0 {
			// A mention is louder than a reply, and says the same thing.
			first := mentioning[0]
			e := eventFor(name, is)
			e.Kind, e.Key, e.At = eventMentioned, fmt.Sprintf("%s:%s#%d:%d", eventMentioned, name, n, last.ID), first.CreatedAt
			e.By, e.Detail = uniqueLogins(mentioning), excerpt(first.Body)
			l.add(e)
			continue
		}
		inThread := sameLogin(is.User.Login, login) || hasActor(is.Assignees, login) || requested(n) || mem.Participant || mem.ReviewedByMe
		if !inThread && !mem.ParticipantChecked && l.lookup() {
			// The thread's earlier comments say whether the login is in it.
			// The answer is remembered only when every read worked, so a
			// GitHub error is retried next time rather than taken as "no".
			earlier, err := l.api.ListIssueComments(ctx, name, n)
			checked := err == nil
			if err != nil {
				l.log.Warn("could not read a thread", "repository", name, "number", n, "error", err)
			}
			for _, c := range earlier {
				if sameLogin(c.User.Login, login) {
					mem.Participant = true
				}
			}
			if is.IsPullRequest() && !mem.Participant && checked {
				if !l.lookup() {
					checked = false
				} else if reviews, err := l.api.ListReviews(ctx, name, n); err != nil {
					l.log.Warn("could not read reviews", "repository", name, "number", n, "error", err)
					checked = false
				} else {
					for _, r := range reviews {
						if sameLogin(r.User.Login, login) && r.State != "PENDING" {
							mem.Participant, mem.ReviewedByMe = true, true
						}
					}
				}
			}
			mem.ParticipantChecked = checked
			if checked || mem.Participant {
				l.remember(target)
			}
			inThread = mem.Participant
		}
		if !inThread {
			continue
		}
		e := eventFor(name, is)
		e.Kind, e.Key, e.At = eventReplied, fmt.Sprintf("%s:%s#%d:%d", eventReplied, name, n, last.ID), last.CreatedAt
		e.By = uniqueLogins(others)
		e.Detail = excerpt(last.Body)
		if len(others) > 1 {
			e.Detail = fmt.Sprintf("%d new comments; the latest: %s", len(others), e.Detail)
		}
		l.add(e)
	}

	// Open pull requests: what moved on them, and what is waiting or stale.
	staleAfter := time.Duration(l.d.StaleAfterSeconds) * time.Second
	remindEvery := time.Duration(l.d.RemindEverySeconds) * time.Second
	for i := range pulls {
		pr := &pulls[i]
		target := digestTarget{name, pr.Number}
		mine := sameLogin(pr.User.Login, login)
		asked := hasActor(pr.RequestedReviewers, login)
		assigned := hasActor(pr.Assignees, login)
		askedBefore := l.said(fmt.Sprintf("%s:%s#%d", eventReviewRequested, name, pr.Number)) != nil
		known := l.peekMemory(target)
		if !repo.Unreviewed && !mine && !asked && !assigned && !askedBefore && (known == nil || !(known.Participant || known.ReviewedByMe)) {
			// Nothing to do with the login; not worth remembering.
			continue
		}
		mem := l.memoryOf(target, pr.Title, pr.HTMLURL)
		head := pr.Head.SHA
		if mem.Head != head {
			if mem.Head != "" && mem.ReviewedByMe && !mine {
				e := eventForPull(name, pr)
				e.Kind, e.Key, e.At = eventPushed, fmt.Sprintf("%s:%s#%d:%s", eventPushed, name, pr.Number, short(head)), l.now
				e.Detail = "new commits since you reviewed it"
				l.add(e)
			}
			mem.HeadAt = l.now
			if mem.Head == "" {
				mem.HeadAt = pr.CreatedAt
			}
			mem.Head, mem.ChecksState = head, ""
			l.remember(target)
		}
		if asked && !askedBefore {
			e := eventForPull(name, pr)
			e.Kind, e.Key, e.At = eventReviewRequested, fmt.Sprintf("%s:%s#%d", eventReviewRequested, name, pr.Number), l.now
			l.add(e)
		}
		if assigned && !mine && l.said(fmt.Sprintf("%s:%s#%d", eventAssigned, name, pr.Number)) == nil {
			e := eventForPull(name, pr)
			e.Kind, e.Key, e.At = eventAssigned, fmt.Sprintf("%s:%s#%d", eventAssigned, name, pr.Number), l.now
			l.add(e)
		}
		since := mem.HeadAt
		if since.IsZero() {
			since = pr.CreatedAt
		}
		staleCandidate := !pr.Draft && (repo.Unreviewed || mine) && l.now.Sub(since) >= staleAfter
		needReviews := mine || (staleCandidate && !mem.Reviewed) || (askedBefore && !asked && !mem.ReviewedByMe)
		haveReviews := false
		var changesAt *time.Time
		if needReviews && l.lookup() {
			reviews, err := l.api.ListReviews(ctx, name, pr.Number)
			if err != nil {
				l.log.Warn("could not read reviews", "repository", name, "number", pr.Number, "error", err)
			} else {
				haveReviews = true
				var latest *gh.Review
				for j := range reviews {
					r := &reviews[j]
					switch {
					case r.State == "PENDING":
						continue
					case sameLogin(r.User.Login, login):
						mem.ReviewedByMe, mem.Participant = true, true
					case sameLogin(r.User.Login, pr.User.Login) || r.User.Bot():
					default:
						mem.Reviewed = true
						if latest == nil || r.SubmittedAt.After(latest.SubmittedAt) {
							latest = r
						}
						if mine && r.State == "CHANGES_REQUESTED" && !r.SubmittedAt.Before(cursor) {
							e := eventForPull(name, pr)
							e.Kind, e.Key, e.At = eventChangesRequested, fmt.Sprintf("%s:%s#%d:%d", eventChangesRequested, name, pr.Number, r.ID), r.SubmittedAt
							e.By = []string{r.User.Login}
							l.add(e)
						}
					}
				}
				if mine && latest != nil && latest.State == "CHANGES_REQUESTED" && latest.CommitID == head {
					at := latest.SubmittedAt
					changesAt = &at
				}
				l.remember(target)
			}
		}
		if mine && (mem.ChecksHead != head || mem.ChecksState == "pending") && l.lookup() {
			checks, err := l.api.ListChecks(ctx, name, head)
			if err != nil {
				l.log.Warn("could not read checks", "repository", name, "number", pr.Number, "error", err)
			} else {
				state, failed := summarizeChecks(checks)
				mem.ChecksHead, mem.ChecksState = head, state
				l.remember(target)
				key := fmt.Sprintf("%s:%s#%d:%s", eventChecksFailed, name, pr.Number, short(head))
				if state == "failed" && l.said(key) == nil {
					e := eventForPull(name, pr)
					e.Kind, e.Key, e.At = eventChecksFailed, key, l.now
					e.Detail = "failed: " + strings.Join(failed, ", ")
					l.add(e)
				}
			}
		}
		// States.
		switch {
		case asked:
			start := l.now
			if it, ok := l.items[fmt.Sprintf("%s:%s#%d", eventReviewRequested, name, pr.Number)]; ok {
				start = it.FirstSeenAt
			}
			e := eventForPull(name, pr)
			e.Detail = "you were asked to review and have not"
			l.remind(eventWaiting, e, start, remindEvery)
		case mine && changesAt != nil:
			e := eventForPull(name, pr)
			e.Detail = "changes were requested and nothing was pushed since"
			l.remind(eventWaiting, e, *changesAt, remindEvery)
		}
		if staleCandidate && haveReviews && !mem.Reviewed {
			e := eventForPull(name, pr)
			e.Detail = "no review from anyone"
			l.remind(eventStale, e, since, 0)
		}
	}
	return nil
}

// summarizeChecks says what a commit's checks amount to and names the failed
// ones.
func summarizeChecks(checks []gh.Check) (state string, failed []string) {
	state = "passed"
	for _, c := range checks {
		switch c.State {
		case gh.CheckFailed:
			failed = append(failed, c.Name)
		case gh.CheckPending:
			if state == "passed" {
				state = "pending"
			}
		}
	}
	if len(failed) > 0 {
		state = "failed"
	}
	return state, failed
}

// ---- schedule ----

// runDigestScheduler looks at digests as they come due until ctx ends.
func (s *Server) runDigestScheduler(ctx context.Context) {
	ticker := time.NewTicker(digestTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s.lookAtDueDigests(ctx)
	}
}

// lookAtDueDigests looks at every digest that is due, once.
func (s *Server) lookAtDueDigests(ctx context.Context) {
	due, err := s.store.ClaimDueDigests(ctx, digestLease, digestBatch)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("could not look up digests that are due", "error", err)
		}
		return
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		one, cancel := context.WithTimeout(ctx, digestLease)
		if _, _, err := s.lookDigest(one, d, store.TriggerSchedule); err != nil {
			s.log.Warn("digest look failed", "digest", d.Name, "error", err)
		}
		cancel()
	}
}

// digestAPI is a client for the connection a digest reads with.
func (s *Server) digestAPI(conn *store.Connection) (*gh.API, error) {
	if conn.Kind != store.KindGitHubUser {
		return nil, errors.New("digests read GitHub as a GitHub user; connect a personal access token")
	}
	token, err := s.userToken(conn)
	if err != nil {
		return nil, err
	}
	return &gh.API{APIURL: conn.APIURL, Token: token}, nil
}

// lookDigest looks at a digest once: it reads its repositories and, when
// there is something to say, queues the run that says it. It records the
// outcome on the digest and returns the run, or why there is none.
func (s *Server) lookDigest(ctx context.Context, d *store.Digest, trigger string) (*store.Run, string, error) {
	now := time.Now()
	next := nextDigestDue(d, now)
	// record keeps the look's outcome on the digest, for the page to show.
	record := func(cursor *time.Time, problem, outcome string) {
		if outcome == "" {
			outcome = problem
		}
		if err := s.store.SetDigestLooked(context.WithoutCancel(ctx), d.ID, &next, cursor, problem, outcome); err != nil {
			s.log.Error("could not record the digest look", "digest", d.ID, "error", err)
		}
	}
	conn, err := s.store.Connection(ctx, d.ConnectionID)
	if err != nil {
		record(nil, "the connection is gone", "")
		return nil, "the connection is gone", err
	}
	api, err := s.digestAPI(conn)
	if err != nil {
		record(nil, err.Error(), "")
		return nil, err.Error(), err
	}
	items, err := s.store.ListDigestItems(ctx, d.ID)
	if err != nil {
		record(nil, "the digest's memory could not be read", "")
		return nil, "the digest's memory could not be read", err
	}
	look, err := lookAtDigest(ctx, d, api, now, items, s.log.With("digest", d.Name))
	if err != nil {
		problem := "GitHub could not be read: " + errText(err)
		var apiErr *gh.APIError
		if errors.As(err, &apiErr) {
			problem = "GitHub could not be read (" + apiErr.Message + ")"
			if apiErr.RateLimited {
				retry := apiErr.RetryAt
				if retry.IsZero() {
					retry = now.Add(digestRetryAfterLimit)
				}
				if retry.After(next) {
					next = retry
				}
				problem = "GitHub rate limited the connection's token; trying again at " + retry.UTC().Format(time.RFC3339)
			}
		}
		record(nil, problem, "")
		return nil, problem, err
	}
	bg := context.WithoutCancel(ctx)
	for _, t := range look.Forget {
		if err := s.store.ForgetDigestTarget(bg, d.ID, t.Repository, int32(t.Number)); err != nil {
			s.log.Error("could not forget a closed target", "digest", d.ID, "target", t.String(), "error", err)
		}
	}
	if len(look.Events) == 0 {
		// Nothing to tell, so what was learned is remembered right away.
		if err := s.store.UpsertDigestItems(bg, look.Memory); err != nil {
			s.log.Error("could not remember what the digest saw", "digest", d.ID, "error", err)
		}
		record(&look.Cursor, "", "nothing new to say")
		return nil, "nothing new to say", nil
	}
	events, err := json.Marshal(look.Events)
	if err != nil {
		return nil, "", err
	}
	// What was learned travels with the run and is remembered only once the
	// message is sent: a push or a failed check that a failed run did not
	// tell about is found again by the next look.
	memory, err := json.Marshal(look.Memory)
	if err != nil {
		return nil, "", err
	}
	n := store.NewRun{
		Kind: store.KindDigest, OrgID: d.OrgID, DigestID: &d.ID, DigestEvents: events, DigestMemory: memory,
		DigestCursor: &look.Cursor, Trigger: trigger, Harness: defaultHarness, PRTitle: d.Name,
		Prompt: buildDigestPrompt(d, look.Events, look.Dropped, look.Notes, now),
	}
	if cred, err := s.store.DefaultModelCredential(bg, d.OrgID); err == nil {
		n.ModelCredentialID, n.ModelCredentialName, n.ModelCredentialSource = &cred.ID, cred.Name, store.CredentialDefault
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, "", err
	}
	run, _, superseded, err := s.store.QueueRun(bg, n)
	if err != nil {
		record(nil, "the run could not be queued", "")
		return nil, "", err
	}
	for _, old := range superseded {
		s.runs.stop(old.ID)
	}
	if err := s.store.SetDigestRun(bg, d.ID, run.ID); err != nil {
		s.log.Error("could not record the digest's run", "digest", d.ID, "error", err)
	}
	record(nil, "", fmt.Sprintf("run queued with %d event(s)", len(look.Events)))
	line := fmt.Sprintf("Found %d event(s) in %d repositories", len(look.Events), len(d.Repositories))
	if look.Dropped > 0 {
		line += fmt.Sprintf("; the %d oldest were left out", look.Dropped)
	}
	_ = s.store.AppendRunLog(bg, run.ID, "phase", line)
	for _, note := range look.Notes {
		_ = s.store.AppendRunLog(bg, run.ID, "phase", note)
	}
	s.wakeDispatcher()
	return run, "", nil
}

// nextDigestDue is when a digest is next due after now: by its interval, or
// the next of its times of day on one of its weekdays, in its time zone.
func nextDigestDue(d *store.Digest, now time.Time) time.Time {
	if d.IntervalSeconds > 0 {
		return now.Add(time.Duration(d.IntervalSeconds) * time.Second)
	}
	loc := d.Location()
	local := now.In(loc)
	days := map[int]bool{}
	for _, w := range d.Weekdays {
		days[int(w)] = true
	}
	if len(days) == 0 {
		for w := 1; w <= 5; w++ {
			days[w] = true
		}
	}
	var best time.Time
	for offset := 0; offset <= 7; offset++ {
		day := local.AddDate(0, 0, offset)
		if !days[int(day.Weekday())] {
			continue
		}
		for _, t := range d.Times {
			var h, m int
			if _, err := fmt.Sscanf(t, "%d:%d", &h, &m); err != nil {
				continue
			}
			at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
			if !at.After(now) {
				continue
			}
			if best.IsZero() || at.Before(best) {
				best = at
			}
		}
	}
	if best.IsZero() {
		// No times at all: once a day at the same hour.
		return now.Add(24 * time.Hour)
	}
	return best
}

// finishDigest turns a run's answer into the message, sends it to the webhook
// when the digest has one, and records what was said. The cursor moves only
// when that worked, so a failed delivery tells the same things next time.
func (s *Server) finishDigest(ctx context.Context, run *store.Run, result *reagentv1.RunResult, logLine func(kind, text string)) {
	fail := func(detail string, err error) { s.failRun(ctx, nil, run, detail, err) }
	if run.DigestID == nil {
		fail("the run names no digest", nil)
		return
	}
	d, err := s.store.GetDigest(ctx, run.OrgID, *run.DigestID)
	if err != nil {
		fail("the digest was deleted", err)
		return
	}
	var events []digestEvent
	if len(run.DigestEvents) > 0 {
		if err := json.Unmarshal(run.DigestEvents, &events); err != nil {
			fail("the run's events could not be read", err)
			return
		}
	}
	lines, note, dropped := validateDigestAnswer(events, result.GetDigest())
	if dropped > 0 {
		logLine("phase", fmt.Sprintf("Dropped %d line(s) that named no event or repeated one", dropped))
	}
	now := time.Now()
	cursor := now
	if run.DigestCursor != nil {
		cursor = *run.DigestCursor
	}
	if still, _ := s.store.RunStillRunning(ctx, run.ID); !still {
		return
	}
	if len(lines) == 0 && note == "" {
		if _, err := s.store.FinishRun(ctx, run.ID, store.RunSucceeded, "nothing worth saying", "", "", nil); err != nil {
			s.log.Error("could not record the finished digest", "run", run.ID, "error", err)
			return
		}
		s.rememberDigestLook(ctx, run)
		if err := s.store.DigestSent(ctx, d.ID, cursor, now); err != nil {
			s.log.Error("could not move the digest's cursor", "run", run.ID, "error", err)
		}
		logLine("phase", "The reviewer found nothing worth saying")
		return
	}
	message := renderDigestText(lines, note)
	// The message is kept before it is delivered, so that a run whose
	// delivery fails still shows what it would have said.
	if kept, err := renderDigestMessage(lines, note); err == nil {
		if err := s.store.SetRunDigestMessage(ctx, run.ID, kept); err != nil {
			s.log.Error("could not keep the digest's message", "run", run.ID, "error", err)
		}
	}
	if d.WebhookURL != "" {
		runURL := fmt.Sprintf("%s/orgs/%s/runs/%s", s.cfg.ExternalURL, orgSlugOf(ctx, s, run.OrgID), run.ID)
		bodies, err := renderDigestPayloads(d, lines, note, now, runURL)
		if err != nil {
			fail("the message could not be rendered", err)
			return
		}
		if len(bodies) > 1 {
			logLine("phase", fmt.Sprintf("Sending %d item(s) to the webhook in %d messages", len(lines), len(bodies)))
		} else {
			logLine("phase", fmt.Sprintf("Sending %d item(s) to the webhook", len(lines)))
		}
		if err := s.deliverDigest(ctx, d, run, bodies); err != nil {
			fail("the message was written but could not be delivered: "+err.Error(), err)
			return
		}
	}
	if err := s.store.MarkDigestItemsSent(ctx, sentItems(d, lines), now); err != nil {
		s.log.Error("could not record what the digest said", "run", run.ID, "error", err)
	}
	finished, err := s.store.FinishRun(ctx, run.ID, store.RunSucceeded, "", message, "", nil)
	if err != nil {
		s.log.Error("could not record the finished digest", "run", run.ID, "error", err)
		return
	}
	if !finished {
		return
	}
	s.rememberDigestLook(ctx, run)
	if err := s.store.DigestSent(ctx, d.ID, cursor, now); err != nil {
		s.log.Error("could not move the digest's cursor", "run", run.ID, "error", err)
	}
	if d.WebhookURL != "" {
		logLine("phase", "Message sent")
	} else {
		logLine("phase", "Message written; the digest has no webhook, so it is only shown here")
	}
	s.log.Info("digest sent", "run", run.ID, "digest", d.Name, "items", len(lines))
}

// rememberDigestLook applies what the run's look learned, now that its
// message is told.
func (s *Server) rememberDigestLook(ctx context.Context, run *store.Run) {
	if len(run.DigestMemory) == 0 {
		return
	}
	var memory []store.DigestItem
	if err := json.Unmarshal(run.DigestMemory, &memory); err != nil {
		s.log.Error("could not read what the digest's look learned", "run", run.ID, "error", err)
		return
	}
	if err := s.store.UpsertDigestItems(ctx, memory); err != nil {
		s.log.Error("could not remember what the digest saw", "run", run.ID, "error", err)
	}
}

// orgSlugOf is an org's slug, for links; empty when it cannot be read.
func orgSlugOf(ctx context.Context, s *Server, orgID string) string {
	slug, err := s.store.OrgSlug(ctx, orgID)
	if err != nil {
		return ""
	}
	return slug
}
