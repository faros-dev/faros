package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

// A follow-up that waits for a merge can be tracked as an issue in the
// repository, when the repository has follow_up_issues on. The issue is where
// the people of the repository see what the reviewer was asked to do and has
// not done yet, without opening faros:
//
//   - It is opened when the follow-up is recorded: once the run that was
//     asked has written down what is to be done, or when a person adds one
//     from the UI. A follow-up recorded from the wording alone, whose run has
//     not answered, gets none yet; the answer may find nothing asked for.
//   - Comments on it that mention the reviewer, by people who may ask, are
//     added to what is to be done while it waits.
//   - Closing it drops the follow-up.
//   - When the pull request is merged and the follow-up's pull request is
//     opened, that pull request says "Fixes #<issue>", and the issue is
//     closed when it is merged or closed: GitHub acts on "Fixes" only for the
//     default branch. A follow-up done without a pull request, or dropped,
//     closes it with a comment saying why; one that fails says so there and
//     leaves it open, for a retry.
//
// faros keeps what the follow-up is; the issue mirrors it. An issue that
// cannot be opened (issues off in the repository, no access) is not tried
// again, and the follow-up goes on without one.

// issuePermissions are what tracking a follow-up as an issue takes with an
// app: opening, commenting on and closing the issue, reading its comments,
// and seeing whether those who comment may ask.
var issuePermissions = map[string]string{"metadata": "read", "issues": "write", "pull_requests": "read"}

// maxIssueTitle bounds the pull request title quoted in an issue's title.
const maxIssueTitle = 120

// issueNote is why a follow-up has no issue, as the UI shows it; empty when
// it has one, or none was wanted.
func issueNote(f *store.FollowUp) string {
	if f.IssueNumber == 0 && f.IssueNote == store.IssueOpening {
		return "being opened"
	}
	return f.IssueNote
}

// recordTries is how many times the issue just opened for a follow-up is
// written down before giving up: an issue opened and not recorded is never
// synced or closed, and its claim, once expired, opens a second one.
const recordTries = 3

// recordPause is the pause between those tries. A variable for the tests.
var recordPause = time.Second

// openFollowUpIssue opens the issue that tracks a waiting follow-up, when
// the repository wants one and the follow-up has none. It returns the
// issue's number, 0 when there is none. Failing to open one is logged and
// recorded on the follow-up, and changes nothing else.
func (s *Server) openFollowUpIssue(ctx context.Context, t *store.RepositoryTarget, f *store.FollowUp) int32 {
	if f.IssueNumber != 0 {
		return f.IssueNumber
	}
	if !t.Repository.FollowUpIssues || f.State != store.FollowUpWaiting {
		return 0
	}
	log := s.log.With("repository", f.Repository, "pr", f.PRNumber, "follow_up", f.ID)
	if claimed, err := s.store.ClaimFollowUpIssue(ctx, f.ID); err != nil {
		log.Warn("could not claim the follow-up's issue", "error", err)
		return 0
	} else if !claimed {
		// Another caller has it, or it was given up on.
		if now, err := s.store.GetFollowUp(ctx, f.ID); err == nil {
			return now.IssueNumber
		}
		return 0
	}
	giveUp := func(note string, err error) int32 {
		log.Warn("could not open an issue for the follow-up", "error", err)
		if err := s.store.SetFollowUpIssue(ctx, f.ID, 0, "", note); err != nil {
			log.Warn("could not record why the follow-up has no issue", "error", err)
		}
		return 0
	}
	api, err := s.repoAPI(ctx, t, issuePermissions)
	if err != nil {
		// No token now is not a reason never to try again.
		_ = s.store.SetFollowUpIssue(ctx, f.ID, 0, "", "")
		log.Warn("could not get a token to open the follow-up's issue", "error", err)
		return 0
	}
	issue, err := api.CreateIssue(ctx, f.Repository, followUpIssueTitle(f), followUpIssueBody(f, t.Connection.Slug))
	if err != nil {
		return giveUp(issueProblem(err), err)
	}
	for try := 1; ; try++ {
		err := s.store.SetFollowUpIssue(ctx, f.ID, int32(issue.Number), issue.HTMLURL, "")
		if err == nil {
			break
		}
		if try == recordTries || ctx.Err() != nil {
			log.Error("opened an issue for the follow-up but could not record it; it is not tracked", "issue", issue.HTMLURL, "error", err)
			return 0
		}
		select {
		case <-ctx.Done():
		case <-time.After(recordPause):
		}
	}
	log.Info("opened an issue for the follow-up", "issue", issue.Number)
	return int32(issue.Number)
}

// issueProblem says why an issue could not be opened, for the UI.
func issueProblem(err error) string {
	var apiErr *gh.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusGone:
			return "issues are turned off in the repository"
		case http.StatusForbidden, http.StatusNotFound:
			return "the reviewer may not open issues in the repository"
		}
	}
	return "the issue could not be opened: " + errText(err)
}

func followUpIssueTitle(f *store.FollowUp) string {
	title := strings.Join(strings.Fields(f.PRTitle), " ")
	if len(title) > maxIssueTitle {
		title = strings.ToValidUTF8(title[:maxIssueTitle], "") + "…"
	}
	kind := fmt.Sprintf("Follow-up to #%d", f.PRNumber)
	if f.BackportTo != "" {
		kind = fmt.Sprintf("Backport #%d to %s", f.PRNumber, f.BackportTo)
	}
	if title == "" {
		return kind
	}
	return defang(kind + ": " + title)
}

func followUpIssueBody(f *store.FollowUp, reviewer string) string {
	asker := f.AskedBy
	if asker == "" {
		asker = "Someone"
	}
	task := strings.TrimSpace(f.Task)
	if len(task) > maxTask {
		task = strings.ToValidUTF8(task[:maxTask], "") + "…"
	}
	var b strings.Builder
	if f.BackportTo != "" {
		fmt.Fprintf(&b, "%s asked on #%d for it to be backported to %s once it is merged. When #%d is merged, the reviewer opens a pull request against %s with its change, and merging that pull request closes this issue.\n\n",
			defang(asker), f.PRNumber, f.BackportTo, f.PRNumber, f.BackportTo)
	} else {
		fmt.Fprintf(&b, "%s asked on #%d for a follow-up once it is merged. When #%d is merged, the reviewer opens a pull request for it, and merging that pull request closes this issue.\n\n",
			defang(asker), f.PRNumber, f.PRNumber)
	}
	b.WriteString("## What is to be done\n\n")
	b.WriteString(defang(task))
	fmt.Fprintf(&b, "\n\n---\nTracked by the reviewer. While #%d is open, comment here mentioning @%s to add to what is to be done. Close this issue to drop the follow-up.",
		f.PRNumber, reviewer)
	return replyBody(b.String())
}

// commentOnFollowUpIssue says something on a follow-up's issue, if it has
// one. A courtesy: failing changes nothing.
func (s *Server) commentOnFollowUpIssue(ctx context.Context, t *store.RepositoryTarget, f *store.FollowUp, text string) {
	if f == nil || f.IssueNumber == 0 {
		return
	}
	api, err := s.repoAPI(ctx, t, issuePermissions)
	if err == nil {
		_, err = api.CreateComment(ctx, f.Repository, int(f.IssueNumber), replyBody(text))
	}
	if err != nil {
		s.log.Warn("could not comment on the follow-up's issue", "follow_up", f.ID, "issue", f.IssueNumber, "error", err)
	}
}

// closeFollowUpIssue says on a follow-up's issue how the follow-up ended and
// closes it, with reason "completed" or "not_planned". It reads the
// follow-up again, since the caller's copy may be from before the issue was
// opened. A courtesy like the comment: failing changes nothing.
func (s *Server) closeFollowUpIssue(ctx context.Context, t *store.RepositoryTarget, followUpID, reason, text string) {
	f, err := s.store.GetFollowUp(ctx, followUpID)
	if err != nil || f.IssueNumber == 0 {
		return
	}
	api, err := s.repoAPI(ctx, t, issuePermissions)
	if err == nil {
		// Closed already, by "Fixes" or by a person: nothing to add.
		var issue *gh.Issue
		if issue, err = api.GetIssue(ctx, f.Repository, int(f.IssueNumber)); err == nil && issue.State == "closed" {
			return
		}
	}
	if err == nil && text != "" {
		_, err = api.CreateComment(ctx, f.Repository, int(f.IssueNumber), replyBody(text))
	}
	if err == nil {
		err = api.CloseIssue(ctx, f.Repository, int(f.IssueNumber), reason)
	}
	if err != nil {
		s.log.Warn("could not close the follow-up's issue", "follow_up", f.ID, "issue", f.IssueNumber, "error", err)
	}
}

// followUpEndedOnIssue says on a follow-up's issue how the run doing it
// ended. A pull request opened leaves the issue open until that pull
// request is merged or closed (see ownedEndedOnIssue). An answer without
// one closes it. A failure leaves it open, since retrying the run takes the
// follow-up up again, and says so.
func (s *Server) followUpEndedOnIssue(ctx context.Context, t *store.RepositoryTarget, f *store.FollowUp, state, detail string, opened *store.OwnedPullRequest, replyURL string) {
	if f == nil || f.IssueNumber == 0 {
		return
	}
	switch {
	case opened != nil:
		s.commentOnFollowUpIssue(ctx, t, f, fmt.Sprintf("Opened #%d for this. This issue is closed when it is merged.", opened.Number))
	case state == store.FollowUpFailed:
		s.commentOnFollowUpIssue(ctx, t, f, fmt.Sprintf("The follow-up did not finish: %s. This issue stays open; retrying the run takes it up again.", strings.TrimRight(detail, ".")))
	case state == store.FollowUpDone:
		text := "Done without a pull request: nothing was left to change."
		if replyURL != "" {
			text = "Done without a pull request; the answer is at " + replyURL + "."
		}
		s.closeFollowUpIssue(ctx, t, f.ID, "completed", text)
	}
}

// ownedEndedOnIssue closes the issue of the follow-up whose pull request o
// is, now that o is merged or closed. "Fixes" in o's description closes it
// on a merge into the default branch only; this covers any branch, and a
// pull request closed without being merged.
func (s *Server) ownedEndedOnIssue(ctx context.Context, t *store.RepositoryTarget, o *store.OwnedPullRequest, merged bool) {
	f, err := s.store.FollowUpByOwnedPR(ctx, o.ID)
	if err != nil || f.IssueNumber == 0 {
		return
	}
	if merged {
		s.closeFollowUpIssue(ctx, t, f.ID, "completed", fmt.Sprintf("#%d was merged.", o.Number))
		return
	}
	s.closeFollowUpIssue(ctx, t, f.ID, "not_planned", fmt.Sprintf("#%d was closed without being merged, so the follow-up is not done.", o.Number))
}

// syncFollowUpIssue reads the issue of a waiting follow-up. Closed by a
// person, it drops the follow-up, and reports so. Otherwise the comments
// since the last look that mention the reviewer, by people who may ask, are
// added to what is to be done, and the follow-up comes back with them.
func (s *Server) syncFollowUpIssue(ctx context.Context, t *store.RepositoryTarget, f *store.FollowUp) (*store.FollowUp, bool) {
	if f.IssueNumber == 0 {
		return f, false
	}
	log := s.log.With("repository", f.Repository, "pr", f.PRNumber, "follow_up", f.ID, "issue", f.IssueNumber)
	api, err := s.repoAPI(ctx, t, issuePermissions)
	if err != nil {
		log.Warn("could not get a token to read the follow-up's issue", "error", err)
		return f, false
	}
	issue, err := api.GetIssue(ctx, f.Repository, int(f.IssueNumber))
	if err != nil {
		log.Warn("could not read the follow-up's issue", "error", err)
		return f, false
	}
	if issue.State == "closed" {
		who := "someone"
		if issue.ClosedBy != nil && issue.ClosedBy.Login != "" {
			who = "@" + issue.ClosedBy.Login
		}
		detail := fmt.Sprintf("#%d was closed by %s", f.IssueNumber, who)
		moved, err := s.store.MoveFollowUp(ctx, f.ID, store.FollowUpWaiting, store.FollowUpDropped, detail)
		if err != nil {
			log.Error("could not record that the follow-up was dropped", "error", err)
			return f, false
		}
		if moved {
			log.Info("follow-up dropped: " + detail)
			if _, err := s.sayAt(ctx, t, f.PRNumber, f.ThreadCommentID, f.Conversation,
				fmt.Sprintf("#%d, which tracked the follow-up asked for here, was closed, so I will not open a pull request for it.", f.IssueNumber)); err != nil {
				log.Warn("could not say that the follow-up was dropped", "error", err)
			}
		}
		return f, true
	}
	comments, err := api.ListIssueComments(ctx, f.Repository, int(f.IssueNumber))
	if err != nil {
		log.Warn("could not read the comments on the follow-up's issue", "error", err)
		return f, false
	}
	task, seen, skipped := addedOnIssue(f, comments, t.Connection.Slug, func(login string) bool {
		ok, _, err := s.mayAsk(ctx, t, api, login)
		if err != nil {
			log.Warn("could not tell whether a commenter may ask", "login", login, "error", err)
		}
		return ok
	}, func(c gh.Comment) {
		if err := api.ReactToComment(ctx, f.Repository, c.ID, false, "eyes"); err != nil {
			log.Warn("could not react to a comment", "error", err)
		}
	})
	if len(skipped) > 0 {
		// Said once: the comments are read past and not looked at again.
		var who []string
		for _, c := range skipped {
			who = append(who, "@"+c.User.Login)
		}
		s.commentOnFollowUpIssue(ctx, t, f, fmt.Sprintf("%s: I could not add that to what is to be done, which is at its limit of %d characters. Ask on #%d instead, or drop this follow-up and ask again.",
			strings.Join(who, ", "), maxTask, f.PRNumber))
	}
	if seen == f.IssueSeenComment {
		return f, false
	}
	if err := s.store.SetFollowUpIssueSeen(ctx, f.ID, seen, task); err != nil {
		log.Warn("could not record the comments read on the follow-up's issue", "error", err)
		return f, false
	}
	if task != f.Task {
		log.Info("added to the follow-up from its issue")
	}
	out := *f
	out.Task, out.IssueSeenComment = task, seen
	return &out, false
}

// addedOnIssue returns a follow-up's task with what was asked on its issue
// since the last comment read, and the last comment read now. A comment
// counts when it mentions the reviewer and its author may ask; the reviewer's
// own and other bots' are skipped. took is called for each one that counts.
// tooLong are those that count but did not fit in maxTask.
func addedOnIssue(f *store.FollowUp, comments []gh.Comment, reviewer string, may func(login string) bool, took func(gh.Comment)) (task string, seen int64, tooLong []gh.Comment) {
	task, seen = f.Task, f.IssueSeenComment
	for _, c := range comments {
		if c.ID <= f.IssueSeenComment {
			continue
		}
		if c.ID > seen {
			seen = c.ID
		}
		if c.User.Type == "Bot" || c.User.Login == "" || ownReply(c.Body) || strings.EqualFold(c.User.Login, reviewer) {
			continue
		}
		if !mentionedIn(c.Body, reviewer) || !may(c.User.Login) {
			continue
		}
		added := fmt.Sprintf("\n\nAdded later by @%s on #%d, the issue that tracks this:\n\n%s", c.User.Login, f.IssueNumber, boundMessage(c.Body))
		if len(task)+len(added) > maxTask {
			tooLong = append(tooLong, c)
			continue
		}
		task += added
		took(c)
	}
	return task, seen, tooLong
}
