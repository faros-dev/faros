package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

const (
	checkName        = "faros review"
	runTimeout       = 20 * time.Minute
	dispatchInterval = 3 * time.Second
	runLogPageSize   = 2000
)

// Token permissions. The runner only ever gets the first.
var (
	clonePermissions  = map[string]string{"contents": "read"}
	readPRPermissions = map[string]string{"pull_requests": "read"}
	// Checking who wrote a comment, reading the pull request and its
	// comments, and reacting to the comment.
	commandPermissions = map[string]string{"metadata": "read", "pull_requests": "write", "issues": "write"}
	postPermissions    = map[string]string{"pull_requests": "write", "checks": "write"}
	// Posting an answer, in a thread or on the conversation.
	replyPermissions = map[string]string{"pull_requests": "write", "issues": "write"}
)

// runTracker remembers how to stop each run this server is streaming.
type runTracker struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func newRunTracker() *runTracker { return &runTracker{cancels: map[string]context.CancelFunc{}} }

func (t *runTracker) add(id string, cancel context.CancelFunc) {
	t.mu.Lock()
	t.cancels[id] = cancel
	t.mu.Unlock()
}

func (t *runTracker) remove(id string) {
	t.mu.Lock()
	delete(t.cancels, id)
	t.mu.Unlock()
}

// stop ends the run's Execute call, which makes the runner kill the harness.
func (t *runTracker) stop(id string) {
	t.mu.Lock()
	cancel := t.cancels[id]
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ---- GitHub helpers for a run ----

// repoAPI returns a client limited to one repository and the given permissions.
//
// A GitHub user connection has one token for everything its account can do;
// it cannot be narrowed, so the permissions do not apply to it.
func (s *Server) repoAPI(ctx context.Context, t *store.RepositoryTarget, permissions map[string]string) (*gh.API, error) {
	if t.Connection.Kind == store.KindGitHubUser {
		token, err := s.userToken(t.Connection)
		if err != nil {
			return nil, err
		}
		return &gh.API{APIURL: t.Connection.APIURL, Token: token}, nil
	}
	app, err := s.githubApp(t.Connection)
	if err != nil {
		return nil, err
	}
	token, err := app.RepoToken(ctx, t.Installation.ExternalID, t.Repository.ExternalID, permissions)
	if err != nil {
		return nil, err
	}
	return &gh.API{APIURL: t.Connection.APIURL, Token: token}, nil
}

// cloneToken returns what the runner clones the repository with. Empty means
// it clones without credentials.
func (s *Server) cloneToken(ctx context.Context, t *store.RepositoryTarget) (string, error) {
	if t.Connection.Kind == store.KindGitHubUser {
		// A personal access token reaches everything its account can, and
		// cannot be narrowed to one repository the way an installation token
		// is. It leaves the server only when the clone needs it.
		if !t.Repository.Private {
			return "", nil
		}
		return s.userToken(t.Connection)
	}
	app, err := s.githubApp(t.Connection)
	if err != nil {
		return "", err
	}
	return app.RepoToken(ctx, t.Installation.ExternalID, t.Repository.ExternalID, clonePermissions)
}

// setCheck creates or updates the status check of a run. A check is a
// courtesy on the pull request; failing to set it never fails the run.
func (s *Server) setCheck(ctx context.Context, t *store.RepositoryTarget, run *store.Run, check gh.CheckRun) {
	if t == nil || t.Connection.Kind == store.KindGitHubUser {
		// GitHub lets only apps create checks.
		return
	}
	if run.Kind != store.KindReview {
		// The check says how the review of a commit went. An answer is not
		// that, and shows up where it is posted.
		return
	}
	api, err := s.repoAPI(ctx, t, postPermissions)
	if err == nil {
		check.Name, check.HeadSHA = checkName, run.HeadSHA
		// GitHub rejects a details link it cannot reach.
		if publiclyReachable(s.cfg.ExternalURL) {
			check.DetailsURL = fmt.Sprintf("%s/orgs/%s/runs/%s", s.cfg.ExternalURL, t.OrgSlug, run.ID)
		}
		if run.CheckRunID == "" {
			var id string
			if id, err = api.CreateCheckRun(ctx, t.Repository.FullName, check); err == nil {
				run.CheckRunID = id
				err = s.store.SetRunCheck(ctx, run.ID, id)
			}
		} else {
			err = api.UpdateCheckRun(ctx, t.Repository.FullName, run.CheckRunID, check)
		}
	}
	if err != nil {
		s.log.Warn("could not set the status check", "run", run.ID, "status", check.Status, "error", err)
	}
}

// background runs fn detached from the request that triggered it.
func (s *Server) background(fn func(ctx context.Context)) {
	go func() {
		ctx, cancel := context.WithTimeout(store.AsSystem(context.Background()), time.Minute)
		defer cancel()
		fn(ctx)
	}()
}

// tellNotRun says on the pull request that a run ended without doing its work:
// on the status check for a review, in a comment for anything else.
func (s *Server) tellNotRun(ctx context.Context, t *store.RepositoryTarget, run *store.Run, title, detail string) {
	if run.Kind == store.KindDigest {
		// Nothing on GitHub to tell; the digest's page shows it.
		if run.DigestID != nil {
			if err := s.store.SetDigestError(ctx, *run.DigestID, detail); err != nil {
				s.log.Error("could not record that a digest did not run", "run", run.ID, "error", err)
			}
		}
		return
	}
	if t == nil {
		return
	}
	if run.Kind != store.KindReview {
		if run.Kind == store.KindIteration && run.OwnedPRID != nil {
			// Nothing else would take the pull request out of "working".
			if err := s.store.SetOwnedPhase(ctx, *run.OwnedPRID, store.PhaseStopped, "the last iteration did not finish: "+detail); err != nil {
				s.log.Error("could not record that an iteration did not finish", "run", run.ID, "error", err)
			}
		}
		s.tellNotAnswered(ctx, t, run, detail)
		return
	}
	// A review that could not run says nothing about the code, so the check
	// is neutral rather than failed.
	s.setCheck(ctx, t, run, gh.CheckRun{Status: "completed", Conclusion: "neutral", Title: title, Summary: detail})
}

// squashSHA is the commit a run has the runner squash into its checkout:
// the pull request's head, when the run brings it up to date with its base.
func squashSHA(run *store.Run) string {
	if isRebase(run) {
		return run.BaseSHA
	}
	return ""
}

// pickSHA is the commit a run has the runner cherry-pick into its checkout:
// the commit the pull request went in as, when the run backports it. With
// it goes pickHeadSHA, the pull request's own last commit.
func pickSHA(run *store.Run) string {
	if run.BackportTo != "" {
		return run.BaseSHA
	}
	return ""
}

func pickHeadSHA(run *store.Run) string {
	if run.BackportTo != "" {
		return run.PRHeadSHA
	}
	return ""
}

// newRun is a run of a pull request at its current head, configured by cfg.
func newRun(t *store.RepositoryTarget, pr *gh.PullRequest, cfg *runConfig, trigger string) store.NewRun {
	return store.NewRun{
		OrgID:        t.Repository.OrgID,
		RepositoryID: t.Repository.ID,
		PRNumber:     int32(pr.Number),
		PRTitle:      pr.Title,
		PRURL:        pr.HTMLURL,
		HeadSHA:      pr.Head.SHA,
		BaseSHA:      pr.Base.SHA,
		HeadRef:      fmt.Sprintf("refs/pull/%d/head", pr.Number),
		BaseRef:      pr.Base.Ref,
		Trigger:      trigger,
		Harness:      cfg.Harness,
		Prompt:       cfg.prompt(pr),
		// A snapshot: later edits to rules, prompts or skills do not change
		// a run that is already queued.
		AskedBy:       cfg.NoteAuthor,
		RuleName:      cfg.RuleName,
		PromptName:    cfg.PromptName,
		PromptVersion: cfg.PromptVersion,
		RunnerLabels:  cfg.RunnerLabels,
		Skills:        cfg.Skills,

		ModelCredentialID:     cfg.ModelCredentialID,
		ModelCredentialName:   cfg.ModelCredentialName,
		ModelCredentialSource: cfg.ModelCredentialSource,
	}
}

// queueRun queues a review of a pull request at its current head and retires
// any earlier review of the same pull request. The review that was posted
// before, if any, goes into the prompt, so this one continues it.
func (s *Server) queueRun(ctx context.Context, t *store.RepositoryTarget, pr *gh.PullRequest, cfg *runConfig, trigger string) (*store.Run, bool, error) {
	cfg.Earlier = s.earlierReview(ctx, t, pr)
	return s.queue(ctx, t, newRun(t, pr, cfg, trigger))
}

// queue is queueRun for a review that is already put together.
func (s *Server) queue(ctx context.Context, t *store.RepositoryTarget, n store.NewRun) (*store.Run, bool, error) {
	run, created, superseded, err := s.store.QueueRun(ctx, n)
	if err != nil {
		return nil, false, err
	}
	for _, old := range superseded {
		s.runs.stop(old.ID)
	}
	if created {
		s.background(func(ctx context.Context) {
			for _, old := range superseded {
				if old.CheckRunID != "" {
					s.setCheck(ctx, t, old, gh.CheckRun{Status: "completed", Conclusion: "cancelled",
						Title: "Superseded", Summary: "A newer commit was pushed; this review was replaced."})
				}
			}
			s.setCheck(ctx, t, run, gh.CheckRun{Status: "queued", Title: "Waiting for a runner",
				Summary: "The review starts when one of the organization's runners is free."})
		})
		s.wakeDispatcher()
	}
	return run, created, nil
}

// ---- dispatcher ----

func (s *Server) wakeDispatcher() {
	select {
	case s.dispatchWake <- struct{}{}:
	default:
	}
}

// runDispatcher hands queued runs to free runners until ctx ends.
func (s *Server) runDispatcher(ctx context.Context) {
	if n, err := s.store.RequeueOrphanedRuns(ctx); err != nil {
		s.log.Error("could not requeue interrupted runs", "error", err)
	} else if n > 0 {
		s.log.Info("requeued runs interrupted by a restart", "count", n)
	}
	ticker := time.NewTicker(dispatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.dispatchWake:
		}
		s.expireQueuedRuns(ctx)
		for ctx.Err() == nil {
			run, err := s.store.ClaimRun(ctx, s.tunnels.ids())
			if err != nil {
				s.log.Error("dispatch failed", "error", err)
				break
			}
			if run == nil {
				break
			}
			go s.executeRun(ctx, run)
		}
	}
}

// expireQueuedRuns gives up on runs that waited longer than their org allows,
// so a runner that comes back after a long absence does not review stale
// commits.
func (s *Server) expireQueuedRuns(ctx context.Context) {
	expired, err := s.store.ExpireQueuedRuns(ctx)
	if err != nil {
		s.log.Error("could not expire queued runs", "error", err)
		return
	}
	for _, run := range expired {
		s.log.Info("run expired in the queue", "run", run.ID, "repository", run.Repository, "pr", run.PRNumber)
		_ = s.store.AppendRunLog(ctx, run.ID, "error", run.StatusDetail)
		s.background(func(ctx context.Context) {
			if run.Kind == store.KindDigest {
				s.tellNotRun(ctx, nil, run, "Digest did not run", run.StatusDetail)
				return
			}
			if t, err := s.store.RepositoryTarget(ctx, run.OrgID, run.RepositoryID); err == nil {
				s.tellNotRun(ctx, t, run, "Review did not run", run.StatusDetail)
			}
		})
	}
}

// executeRun drives one claimed run from start to posted review.
func (s *Server) executeRun(parent context.Context, run *store.Run) {
	ctx, cancel := context.WithTimeout(parent, runTimeout)
	defer cancel()
	s.runs.add(run.ID, cancel)
	defer s.runs.remove(run.ID)
	// Bookkeeping must still happen after the run's own context is done.
	bg := context.WithoutCancel(parent)

	log := s.log.With("run", run.ID, "repository", run.Repository, "pr", run.PRNumber, "runner", run.RunnerName)
	logLine := func(kind, text string) {
		if err := s.store.AppendRunLog(bg, run.ID, kind, text); err != nil {
			log.Warn("could not write run log", "error", err)
		}
	}

	// A digest has no repository; everything it needs is in its prompt.
	var t *store.RepositoryTarget
	if run.Kind != store.KindDigest {
		var err error
		if t, err = s.store.RepositoryTarget(bg, run.OrgID, run.RepositoryID); err != nil {
			s.failRun(bg, nil, run, "the repository is no longer connected", err)
			return
		}
	}
	fail := func(detail string, err error) { s.failRun(bg, t, run, detail, err) }
	// requeue is for failures that are not the review's fault.
	requeue := func(reason string) {
		st, err := s.store.RequeueRun(bg, run.ID, reason)
		if err != nil {
			log.Error("could not requeue run", "error", err)
			return
		}
		logLine("error", reason)
		if st == store.RunFailed {
			s.tellNotRun(bg, t, run, "Review could not run", reason)
		}
		s.wakeDispatcher()
	}

	cc := s.tunnels.get(deref(run.RunnerID))
	if cc == nil {
		requeue("the runner disconnected before the review started")
		return
	}
	cloneURL, cloneToken := "", ""
	if t != nil {
		cloneURL = t.Connection.BaseURL + "/" + t.Repository.FullName + ".git"
		var err error
		cloneToken, err = s.cloneToken(ctx, t)
		var tokenErr *gh.APIError
		switch {
		case errors.As(err, &tokenErr):
			fail("GitHub did not issue an access token for the repository: "+errText(err), err)
			return
		case err != nil:
			fail("the server could not read the connection's credentials", err)
			return
		}
	}

	// Whether the reviewer may run code, and on which model account unless a
	// rule said so, are the runner's own settings.
	runner, err := s.store.GetRunner(bg, run.OrgID, deref(run.RunnerID))
	if err != nil {
		requeue("the runner was removed before the review started")
		return
	}
	if err := s.runnerCredential(bg, run, runner); err != nil {
		fail("the server could not work out which model credential to use", err)
		return
	}
	model, err := s.modelAccess(bg, run)
	if err != nil {
		fail(err.Error(), err)
		return
	}

	log.Info("run started")
	logLine("phase", "Assigned to runner "+run.RunnerName)
	if model != nil {
		from := ""
		if run.ModelCredentialSource == store.CredentialRunner {
			from = ", set on the runner"
		}
		logLine("phase", "Using model credential "+run.ModelCredentialName+from)
	}
	s.setCheck(bg, t, run, gh.CheckRun{Status: "in_progress", Title: "Review in progress",
		Summary: "Running on " + run.RunnerName + "."})

	deepDive := runner.DeepDive

	// A follow-up and an iteration are the same to a runner: something to
	// answer, possibly by changing the code. What becomes of the change is
	// decided here.
	kind := farosv1.JobKind_JOB_KIND_REVIEW
	switch run.Kind {
	case store.KindFollowUp, store.KindIteration:
		kind = farosv1.JobKind_JOB_KIND_FOLLOW_UP
	case store.KindDigest:
		kind, deepDive = farosv1.JobKind_JOB_KIND_DIGEST, false
	}
	stream, err := farosv1.NewRunnerServiceClient(cc).Execute(ctx, &farosv1.JobAssignment{
		Kind:           kind,
		MayChange:      kind == farosv1.JobKind_JOB_KIND_FOLLOW_UP,
		SquashSha:      squashSHA(run),
		PickSha:        pickSHA(run),
		PickHeadSha:    pickHeadSHA(run),
		DeepDive:       deepDive,
		RunId:          run.ID,
		CloneUrl:       cloneURL,
		BaseSha:        run.BaseSHA,
		HeadSha:        run.HeadSHA,
		HeadRef:        run.HeadRef,
		BaseRef:        run.BaseRef,
		GitToken:       cloneToken,
		Harness:        run.Harness,
		Prompt:         run.Prompt,
		Skills:         skillBundles(run.Skills),
		Model:          model,
		TimeoutSeconds: int64((runTimeout - time.Minute).Seconds()),
	})
	var result *farosv1.RunResult
	for err == nil && result == nil {
		var msg *farosv1.RunMessage
		if msg, err = stream.Recv(); err != nil {
			break
		}
		if e := msg.GetEvent(); e != nil {
			logLine(e.GetKind(), e.GetText())
		}
		result = msg.GetResult()
	}
	if result == nil {
		if still, _ := s.store.RunStillRunning(bg, run.ID); !still {
			// Cancelled or superseded: whoever did that has recorded it.
			log.Info("run stopped")
			return
		}
		if ctx.Err() == context.DeadlineExceeded {
			fail(fmt.Sprintf("the review did not finish within %s", runTimeout), ctx.Err())
			return
		}
		if errors.Is(err, io.EOF) {
			err = errors.New("the runner ended the review without a result")
		}
		log.Warn("run interrupted", "error", err)
		requeue("the runner disconnected during the review")
		return
	}
	if result.GetError() != "" {
		fail(result.GetError(), errors.New(result.GetError()))
		return
	}

	// Posting uses a fresh context: the review is done and paid for, and must
	// not be lost to the run's deadline.
	postCtx, postCancel := context.WithTimeout(bg, 2*time.Minute)
	defer postCancel()
	switch run.Kind {
	case store.KindFollowUp:
		s.finishFollowUp(postCtx, t, run, result, logLine)
		return
	case store.KindIteration:
		s.finishIteration(postCtx, t, run, result, logLine)
		return
	case store.KindDigest:
		s.finishDigest(postCtx, run, result, logLine)
		return
	}
	api, err := s.repoAPI(postCtx, t, postPermissions)
	if err != nil {
		fail("GitHub did not issue a token to post the review: "+errText(err), err)
		return
	}
	files, err := api.ListChangedFiles(postCtx, t.Repository.FullName, int(run.PRNumber))
	if err != nil {
		fail("could not read the pull request's diff from GitHub: "+errText(err), err)
		return
	}
	rows, comments := placeFindings(result.GetFindings(), files)

	if still, _ := s.store.RunStillRunning(postCtx, run.ID); !still {
		log.Info("run stopped before its review was posted")
		return
	}
	logLine("phase", "Posting the review")
	reviewURL, err := api.CreateReview(postCtx, t.Repository.FullName, int(run.PRNumber), run.HeadSHA, reviewBody(result.GetSummary(), rows), comments)
	var apiErr *gh.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnprocessableEntity && len(comments) > 0 {
		// GitHub refused a comment's position. Keep the findings by moving
		// them all into the summary instead of losing the review.
		log.Warn("GitHub rejected inline comments; posting them in the summary", "error", err)
		for i := range rows {
			rows[i].Inline = false
		}
		reviewURL, err = api.CreateReview(postCtx, t.Repository.FullName, int(run.PRNumber), run.HeadSHA, reviewBody(result.GetSummary(), rows), nil)
	}
	if err != nil {
		fail("the review was produced but could not be posted: "+errText(err), err)
		return
	}

	finished, err := s.store.FinishRun(postCtx, run.ID, store.RunSucceeded, "", result.GetSummary(), reviewURL, rows)
	if err != nil {
		log.Error("could not record the finished run", "error", err)
		return
	}
	if !finished {
		return
	}
	logLine("phase", "Review posted")
	conclusion, title := reviewConclusion(rows)
	s.setCheck(postCtx, t, run, gh.CheckRun{Status: "completed", Conclusion: conclusion, Title: title,
		Summary: defang(result.GetSummary())})
	log.Info("run finished", "findings", len(rows))
}

// failRun records a failed run. t may be nil when the repository is gone.
func (s *Server) failRun(ctx context.Context, t *store.RepositoryTarget, run *store.Run, detail string, cause error) {
	s.log.Warn("run failed", "run", run.ID, "detail", detail, "error", cause)
	_ = s.store.AppendRunLog(ctx, run.ID, "error", detail)
	finished, err := s.store.FinishRun(ctx, run.ID, store.RunFailed, detail, "", "", nil)
	if err != nil {
		s.log.Error("could not record the failed run", "run", run.ID, "error", err)
		return
	}
	if !finished {
		return
	}
	if run.Kind == store.KindFollowUp {
		// The follow-up for after a merge this run was doing, if it was one,
		// is left for a person to retry.
		if failed, err := s.store.FinishFollowUpRun(ctx, run.ID, store.FollowUpFailed, detail, nil); err != nil {
			s.log.Error("could not record how a follow-up ended", "run", run.ID, "error", err)
		} else if failed && t != nil {
			if f, err := s.store.FollowUpByRun(ctx, run.ID); err == nil {
				s.followUpEndedOnIssue(ctx, t, f, store.FollowUpFailed, detail, nil, "")
			}
		}
	}
	if t != nil || run.Kind == store.KindDigest {
		s.tellNotRun(ctx, t, run, "Review could not run", detail)
	}
}

func skillBundles(skills []store.SkillSnapshot) []*farosv1.SkillBundle {
	out := make([]*farosv1.SkillBundle, 0, len(skills))
	for _, k := range skills {
		b := &farosv1.SkillBundle{Name: k.Name, Description: k.Description}
		for _, f := range k.Files {
			b.Files = append(b.Files, &farosv1.SkillFile{Path: f.Path, Content: []byte(f.Content)})
		}
		out = append(out, b)
	}
	return out
}

// short is a commit or run ID as people write it.
func short(id string) string {
	if len(id) > 7 {
		return id[:7]
	}
	return id
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// errText is the part of an error worth showing to a user.
func errText(err error) string {
	var apiErr *gh.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Message
	}
	return "request failed"
}

// ---- RunService ----

type runService struct {
	farosv1.UnimplementedRunServiceServer
	s *Server
}

var runStatusPB = map[string]farosv1.Run_Status{
	store.RunQueued:     farosv1.Run_STATUS_QUEUED,
	store.RunRunning:    farosv1.Run_STATUS_RUNNING,
	store.RunSucceeded:  farosv1.Run_STATUS_SUCCEEDED,
	store.RunFailed:     farosv1.Run_STATUS_FAILED,
	store.RunCancelled:  farosv1.Run_STATUS_CANCELLED,
	store.RunSuperseded: farosv1.Run_STATUS_SUPERSEDED,
}

var runKindPB = map[string]farosv1.Run_Kind{
	store.KindReview:    farosv1.Run_KIND_REVIEW,
	store.KindFollowUp:  farosv1.Run_KIND_FOLLOW_UP,
	store.KindIteration: farosv1.Run_KIND_ITERATION,
	store.KindDigest:    farosv1.Run_KIND_DIGEST,
}

var runTriggerPB = map[string]farosv1.Run_Trigger{
	store.TriggerWebhook:  farosv1.Run_TRIGGER_WEBHOOK,
	store.TriggerManual:   farosv1.Run_TRIGGER_MANUAL,
	store.TriggerRetry:    farosv1.Run_TRIGGER_RETRY,
	store.TriggerComment:  farosv1.Run_TRIGGER_COMMENT,
	store.TriggerLabel:    farosv1.Run_TRIGGER_LABEL,
	store.TriggerSchedule: farosv1.Run_TRIGGER_SCHEDULE,
}

func runPB(r *store.Run) *farosv1.Run {
	return &farosv1.Run{
		Id:                r.ID,
		RepositoryId:      r.RepositoryID,
		Repository:        r.Repository,
		BackportTo:        r.BackportTo,
		PullRequestNumber: r.PRNumber,
		PullRequestTitle:  r.PRTitle,
		PullRequestUrl:    r.PRURL,
		HeadSha:           r.HeadSHA,
		BaseSha:           r.BaseSHA,
		Trigger:           runTriggerPB[r.Trigger],
		Status:            runStatusPB[r.Status],
		StatusDetail:      r.StatusDetail,
		RunnerName:        r.RunnerName,
		Harness:           r.Harness,
		Summary:           r.Summary,
		FindingCount:      r.FindingCount,
		ReviewUrl:         r.ReviewURL,
		CreatedAt:         ts(r.CreatedAt),
		StartedAt:         tsPtr(r.StartedAt),
		FinishedAt:        tsPtr(r.FinishedAt),
		RuleName:          r.RuleName,
		PromptName:        r.PromptName,
		PromptVersion:     r.PromptVersion,
		SkillNames:        r.SkillNames,
		RunnerLabels:      r.RunnerLabels,
		PickedRunnerNames: r.PickedRunnerNames,

		ModelCredentialName: r.ModelCredentialName,
		Kind:                runKindPB[r.Kind],
		OwnedPullRequestId:  deref(r.OwnedPRID),
		DigestId:            deref(r.DigestID),
		DigestName:          r.DigestName,
	}
}

func (r *runService) ListRuns(ctx context.Context, req *farosv1.ListRunsRequest) (*farosv1.ListRunsResponse, error) {
	org, err := r.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	limit := int(req.GetPageSize())
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var runs []*store.Run
	if req.GetDigestId() != "" {
		runs, err = r.s.store.ListDigestRuns(ctx, org.ID, req.GetDigestId(), limit)
	} else {
		runs, err = r.s.store.ListRuns(ctx, org.ID, req.GetRepositoryId(), limit)
	}
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListRunsResponse{}
	for _, run := range runs {
		resp.Runs = append(resp.Runs, runPB(run))
	}
	return resp, nil
}

func (r *runService) GetRun(ctx context.Context, req *farosv1.GetRunRequest) (*farosv1.Run, error) {
	org, err := r.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	run, err := r.s.store.GetRun(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	findings, err := r.s.store.ListFindings(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	pb := runPB(run)
	pb.DigestMessage = digestMessagePB(run.DigestMessage)
	for _, f := range findings {
		pb.Findings = append(pb.Findings, &farosv1.RunFinding{
			Path: f.Path, StartLine: f.StartLine, EndLine: f.EndLine, Severity: severityPB(f.Severity),
			Body: f.Body, Suggestion: f.Suggestion, Inline: f.Inline,
		})
	}
	return pb, nil
}

func (r *runService) ListRunLog(ctx context.Context, req *farosv1.ListRunLogRequest) (*farosv1.ListRunLogResponse, error) {
	org, err := r.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	// Establishes that the run belongs to this org before reading its log.
	run, err := r.s.store.GetRun(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	entries, err := r.s.store.ListRunLog(ctx, run.ID, req.GetAfterSeq(), runLogPageSize)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListRunLogResponse{}
	for _, e := range entries {
		resp.Entries = append(resp.Entries, &farosv1.RunLogEntry{Seq: e.Seq, Kind: e.Kind, Text: e.Text, CreatedAt: ts(e.CreatedAt)})
	}
	return resp, nil
}

// loadPullRequest reads a pull request of one of the org's repositories from
// GitHub.
func (s *Server) loadPullRequest(ctx context.Context, org *store.Org, repositoryID string, number int32) (*store.RepositoryTarget, *gh.PullRequest, error) {
	if number < 1 {
		return nil, nil, status.Error(codes.InvalidArgument, "pull_request_number must be positive")
	}
	t, err := s.store.RepositoryTarget(ctx, org.ID, repositoryID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, status.Error(codes.NotFound, "repository not found")
	}
	if err != nil {
		return nil, nil, err
	}
	api, err := s.repoAPI(ctx, t, readPRPermissions)
	if err != nil {
		return nil, nil, githubError(err)
	}
	pr, err := api.GetPullRequest(ctx, t.Repository.FullName, int(number))
	var apiErr *gh.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil, nil, status.Errorf(codes.NotFound, "%s has no pull request #%d", t.Repository.FullName, number)
	}
	if err != nil {
		return nil, nil, githubError(err)
	}
	return t, pr, nil
}

// queueFromGitHub reads the pull request's current state and queues a run. A
// person asked for this review, so a rule that would skip the pull request
// and its draft state do not stop it; the rest of the configuration applies.
func (r *runService) queueFromGitHub(ctx context.Context, org *store.Org, repositoryID string, number int32, trigger string, picked []*store.Runner) (*farosv1.Run, error) {
	t, pr, err := r.s.loadPullRequest(ctx, org, repositoryID, number)
	if err != nil {
		return nil, err
	}
	if pr.State != "open" {
		return nil, status.Errorf(codes.FailedPrecondition, "pull request #%d is %s", number, pr.State)
	}
	cfg, _, err := r.s.resolveConfig(ctx, t, pr)
	if err != nil {
		return nil, githubError(err)
	}
	n := newRun(t, pr, cfg, trigger)
	for _, runner := range picked {
		n.PickedRunnerIDs = append(n.PickedRunnerIDs, runner.ID)
		n.PickedRunnerNames = append(n.PickedRunnerNames, runner.Name)
	}
	run, _, err := r.s.queue(ctx, t, n)
	if err != nil {
		return nil, err
	}
	return runPB(run), nil
}

// maxPickedRunners bounds how many runners one run can be limited to.
const maxPickedRunners = 50

// pickedRunners are the org's runners with the given IDs, by name. A runner
// the org does not have is an error: a run limited to it would wait for ever.
func (r *runService) pickedRunners(ctx context.Context, org *store.Org, ids []string) ([]*store.Runner, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > maxPickedRunners {
		return nil, status.Errorf(codes.InvalidArgument, "pick at most %d runners", maxPickedRunners)
	}
	all, err := r.s.store.ListRunners(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var picked []*store.Runner
	for _, runner := range all {
		if want[runner.ID] {
			picked = append(picked, runner)
			delete(want, runner.ID)
		}
	}
	if len(want) > 0 {
		return nil, status.Error(codes.InvalidArgument, "a picked runner does not exist in this organization")
	}
	return picked, nil
}

func (r *runService) CreateRun(ctx context.Context, req *farosv1.CreateRunRequest) (*farosv1.Run, error) {
	org, err := r.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	picked, err := r.pickedRunners(ctx, org, req.GetRunnerIds())
	if err != nil {
		return nil, err
	}
	return r.queueFromGitHub(ctx, org, req.GetRepositoryId(), req.GetPullRequestNumber(), store.TriggerManual, picked)
}

func (r *runService) RetryRun(ctx context.Context, req *farosv1.RetryRunRequest) (*farosv1.Run, error) {
	org, err := r.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	run, err := r.s.store.GetRun(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	if run.Kind == store.KindDigest {
		return r.rerunDigest(ctx, run)
	}
	if run.Kind == store.KindIteration {
		// An iteration is started by what happens on the reviewer's own pull
		// request, and the next one covers whatever this one missed.
		return nil, status.Error(codes.FailedPrecondition, "work on the reviewer's own pull request cannot be rerun; comment on that pull request, mentioning the reviewer")
	}
	if run.Kind == store.KindFollowUp && run.Status != store.RunFailed && run.Status != store.RunCancelled {
		// An answered question is not answered twice, and one still waiting
		// needs no second run.
		return nil, status.Error(codes.FailedPrecondition, "only a follow-up that failed or was cancelled can be rerun; reply in the thread, mentioning the reviewer, to ask again")
	}
	// A retry stays on the runners the run was started for, as far as they
	// still exist.
	var picked []*store.Runner
	if len(run.PickedRunnerIDs) > 0 {
		all, err := r.s.store.ListRunners(ctx, org.ID)
		if err != nil {
			return nil, err
		}
		for _, runner := range all {
			if slices.Contains(run.PickedRunnerIDs, runner.ID) {
				picked = append(picked, runner)
			}
		}
		if len(picked) == 0 {
			return nil, status.Error(codes.FailedPrecondition, "the runners picked for this run no longer exist; start a new review")
		}
	}
	if run.Kind == store.KindFollowUp {
		return r.rerunFollowUp(ctx, run, picked)
	}
	return r.queueFromGitHub(ctx, org, run.RepositoryID, run.PRNumber, store.TriggerRetry, picked)
}

// rerunFollowUp queues a follow-up that ended without an answer once more,
// as it was asked: the same question about the same commit, with the rule,
// prompt and skills the run was queued with. Nothing is read from GitHub
// again, so what was said in the thread since is not part of it; a new reply
// there is how to ask about that.
func (r *runService) rerunFollowUp(ctx context.Context, old *store.Run, picked []*store.Runner) (*farosv1.Run, error) {
	n := store.NewRun{
		Kind:            store.KindFollowUp,
		ThreadCommentID: old.ThreadCommentID,
		ReplyCommentID:  old.ReplyCommentID,
		Conversation:    old.Conversation,
		FollowUpID:      old.FollowUpID,
		AskedBy:         old.AskedBy,
		OrgID:           old.OrgID,
		RepositoryID:    old.RepositoryID,
		PRNumber:        old.PRNumber,
		PRTitle:         old.PRTitle,
		PRURL:           old.PRURL,
		HeadSHA:         old.HeadSHA,
		BaseSHA:         old.BaseSHA,
		HeadRef:         old.HeadRef,
		BaseRef:         old.BaseRef,
		BackportTo:      old.BackportTo,
		PRHeadSHA:       old.PRHeadSHA,
		Trigger:         store.TriggerRetry,
		Harness:         old.Harness,
		Prompt:          old.Prompt,
		RuleName:        old.RuleName,
		PromptName:      old.PromptName,
		PromptVersion:   old.PromptVersion,
		RunnerLabels:    old.RunnerLabels,
		Skills:          old.Skills,
	}
	// A credential deleted since leaves only its name behind. The rerun then
	// uses the runner's own login, and says so.
	if old.ModelCredentialID != nil {
		n.ModelCredentialID, n.ModelCredentialName, n.ModelCredentialSource = old.ModelCredentialID, old.ModelCredentialName, old.ModelCredentialSource
	}
	for _, runner := range picked {
		n.PickedRunnerIDs = append(n.PickedRunnerIDs, runner.ID)
		n.PickedRunnerNames = append(n.PickedRunnerNames, runner.Name)
	}
	run, _, superseded, err := r.s.store.QueueRun(ctx, n)
	if err != nil {
		return nil, err
	}
	for _, s := range superseded {
		r.s.runs.stop(s.ID)
	}
	// A follow-up for after a merge that the old run was doing is done by
	// the new one.
	if err := r.s.store.RelinkFollowUpRun(ctx, old.ID, run.ID); err != nil {
		r.s.log.Warn("could not hand a follow-up to the rerun", "run", run.ID, "error", err)
	}
	line := "Rerun"
	if id := identityFrom(ctx); id != nil && id.user != nil {
		line += " by @" + id.user.Login
	}
	if old.AskedBy != "" {
		line += " of what " + old.AskedBy + " asked"
	}
	_ = r.s.store.AppendRunLog(ctx, run.ID, "phase", line)
	r.s.wakeDispatcher()
	return runPB(run), nil
}

// rerunDigest queues a digest run that ended without its message once more,
// with the events its look found. GitHub is not read again; "Run now" on the
// digest does that. Only the digest's latest run can be rerun, and only while
// no later look has moved past it: an older run's events are either told
// already or found again by the look that came after.
func (r *runService) rerunDigest(ctx context.Context, old *store.Run) (*farosv1.Run, error) {
	if old.Status != store.RunFailed && old.Status != store.RunCancelled {
		return nil, status.Error(codes.FailedPrecondition, "only a digest run that failed or was cancelled can be rerun; use \"Run now\" on the Digests page to look again")
	}
	if old.DigestID == nil {
		return nil, status.Error(codes.FailedPrecondition, "the digest was deleted")
	}
	d, err := r.s.store.GetDigest(ctx, old.OrgID, *old.DigestID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.FailedPrecondition, "the digest was deleted")
	}
	if err != nil {
		return nil, err
	}
	if d.LastRunID == nil || *d.LastRunID != old.ID || (old.DigestCursor != nil && !d.CursorAt.Before(*old.DigestCursor)) {
		return nil, status.Error(codes.FailedPrecondition, "the digest has looked again since this run; rerun its latest run, or use \"Run now\" on the Digests page")
	}
	n := store.NewRun{
		Kind:         store.KindDigest,
		OrgID:        old.OrgID,
		DigestID:     old.DigestID,
		DigestEvents: old.DigestEvents,
		DigestMemory: old.DigestMemory,
		DigestCursor: old.DigestCursor,
		Trigger:      store.TriggerRetry,
		Harness:      old.Harness,
		Prompt:       old.Prompt,
		PRTitle:      old.PRTitle,
	}
	// A credential deleted since leaves only its name behind. The rerun then
	// uses the runner's own login.
	if old.ModelCredentialID != nil {
		n.ModelCredentialID, n.ModelCredentialName, n.ModelCredentialSource = old.ModelCredentialID, old.ModelCredentialName, old.ModelCredentialSource
	}
	run, _, superseded, err := r.s.store.QueueRun(ctx, n)
	if err != nil {
		return nil, err
	}
	for _, s := range superseded {
		r.s.runs.stop(s.ID)
	}
	if err := r.s.store.SetDigestRun(ctx, d.ID, run.ID); err != nil {
		r.s.log.Error("could not record the digest's run", "digest", d.ID, "error", err)
	}
	line := "Rerun"
	if id := identityFrom(ctx); id != nil && id.user != nil {
		line += " by @" + id.user.Login
	}
	_ = r.s.store.AppendRunLog(ctx, run.ID, "phase", line+" with the events the earlier run found")
	r.s.wakeDispatcher()
	return runPB(run), nil
}

func (r *runService) CancelRun(ctx context.Context, req *farosv1.CancelRunRequest) (*farosv1.Run, error) {
	org, err := r.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	run, err := r.s.store.CancelRun(ctx, org.ID, req.GetId())
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.FailedPrecondition, "this run already ended (%s)", run.Status)
	}
	if err != nil {
		return nil, err
	}
	r.s.runs.stop(run.ID)
	if run.CheckRunID != "" {
		r.s.background(func(ctx context.Context) {
			if t, err := r.s.store.RepositoryTarget(ctx, run.OrgID, run.RepositoryID); err == nil {
				r.s.setCheck(ctx, t, run, gh.CheckRun{Status: "completed", Conclusion: "cancelled",
					Title: "Cancelled", Summary: "The review was cancelled in faros."})
			}
		})
	}
	_ = r.s.store.AppendRunLog(ctx, run.ID, "phase", "Cancelled by "+currentUser(ctx).Login)
	return runPB(run), nil
}

func (r *runService) DeleteRun(ctx context.Context, req *farosv1.DeleteRunRequest) (*farosv1.DeleteRunResponse, error) {
	org, err := r.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	// A run that is still going is stopped first, the way Cancel stops it:
	// the runner must not go on working for a run nobody can see.
	if _, err := r.CancelRun(ctx, &farosv1.CancelRunRequest{Org: req.GetOrg(), Id: req.GetId()}); err != nil && status.Code(err) != codes.FailedPrecondition {
		return nil, err
	}
	if err := r.s.store.DeleteRun(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	return &farosv1.DeleteRunResponse{}, nil
}

// queueFromWebhook handles a pull request event for a known installation and
// returns the delivery status and detail to record.
func (s *Server) queueFromWebhook(ctx context.Context, inst *store.Installation, event *gh.Event) (string, string, error) {
	pr := event.PullRequest
	label := "pull request #" + strconv.Itoa(pr.Number)
	repo, err := s.store.RepositoryByExternalID(ctx, inst.ID, strconv.FormatInt(event.Repository.ID, 10))
	if errors.Is(err, store.ErrNotFound) {
		return store.DeliveryIgnored, label + ": the repository is not known here; run Sync", nil
	}
	if err != nil {
		return "", "", err
	}
	if event.Action == "closed" {
		// A follow-up waiting for this pull request to be merged is looked at
		// now rather than at the next interval.
		if due, err := s.store.FollowUpsDue(ctx, repo.ID, int32(pr.Number)); err != nil {
			return "", "", err
		} else if due {
			s.wakeOwnedWatcher()
		}
		// The end of a pull request the reviewer opened and looks after.
		if owned, err := s.ownedClosed(ctx, repo.ID, pr); err != nil {
			return "", "", err
		} else if owned {
			return store.DeliveryProcessed, label + ": the reviewer's own pull request is done with", nil
		}
	}
	switch {
	case !repo.Enabled:
		return store.DeliveryIgnored, label + ": reviews are off for this repository", nil
	case event.Action != "opened" && event.Action != "synchronize" && event.Action != "reopened" && event.Action != "ready_for_review":
		return store.DeliveryIgnored, label + ": this action does not trigger a review", nil
	case !repo.AutoReview:
		return store.DeliveryIgnored, label + ": automatic reviews are off for this repository; comment " + reviewCommand + " to ask for one", nil
	case pr.Head.SHA == "" || pr.Base.SHA == "":
		return store.DeliveryIgnored, label + ": the event carries no commits", nil
	}
	if pr.FromFork() {
		// Code from outside the repository only runs on a runner when a
		// member asks for it, or when the organization trusts everyone
		// behind it: the author, the fork's owner, and whoever pushed.
		trusted, err := s.store.TrustedForkAuthors(ctx, inst.OrgID)
		if err != nil {
			return "", "", err
		}
		if !trustedFork(trusted, pr, event.Sender) {
			return store.DeliveryIgnored, label + ": " + forkSkip, nil
		}
	}
	t, err := s.store.RepositoryTarget(ctx, inst.OrgID, repo.ID)
	if err != nil {
		return "", "", err
	}
	cfg, skip, err := s.resolveConfig(ctx, t, pr)
	if err != nil {
		return "", "", err
	}
	if skip != "" {
		return store.DeliveryIgnored, label + ": " + skip, nil
	}
	_, created, err := s.queueRun(ctx, t, pr, cfg, store.TriggerWebhook)
	if err != nil {
		return "", "", err
	}
	if !created {
		return store.DeliveryIgnored, label + ": a review of this commit is already queued or running", nil
	}
	detail := label + ": review queued"
	if cfg.RuleName != "" {
		detail += fmt.Sprintf(" by rule %q", cfg.RuleName)
	}
	return store.DeliveryProcessed, detail, nil
}

// queueFromComment handles a comment on a pull request. A comment that starts
// with "/review", from someone who can write to the repository, queues a
// review; the rest of the comment reaches the reviewer as a note. Any other
// comment may be something said to the reviewer; see queueSaid.
//
// Like a review started from the UI, this one was asked for by a person, so a
// rule that would skip the pull request, its draft state and its coming from
// a fork do not stop it.
func (s *Server) queueFromComment(ctx context.Context, inst *store.Installation, event *gh.Event, reviewComment bool) (string, string, error) {
	c := event.Comment
	if event.Action != "created" || c == nil || event.Repository == nil {
		return store.DeliveryIgnored, "only new comments are read", nil
	}
	var number int
	switch {
	case event.PullRequest != nil:
		number = event.PullRequest.Number
	case event.Issue != nil && event.Issue.PullRequest != nil:
		number = event.Issue.Number
	}
	if number == 0 {
		return store.DeliveryIgnored, "the comment is not on a pull request", nil
	}
	label := "pull request #" + strconv.Itoa(number)
	note, command := parseReviewCommand(c.Body)
	if command && (c.User.Type == "Bot" || c.User.Login == "") {
		return store.DeliveryIgnored, label + ": " + reviewCommand + " from a bot is not acted on", nil
	}
	author := "@" + c.User.Login

	repo, err := s.store.RepositoryByExternalID(ctx, inst.ID, strconv.FormatInt(event.Repository.ID, 10))
	if errors.Is(err, store.ErrNotFound) {
		return store.DeliveryIgnored, label + ": the repository is not known here; run Sync", nil
	}
	if err != nil {
		return "", "", err
	}
	if !repo.Enabled {
		return store.DeliveryIgnored, label + ": reviews are off for this repository", nil
	}
	t, err := s.store.RepositoryTarget(ctx, inst.OrgID, repo.ID)
	if err != nil {
		return "", "", err
	}
	client := func(ctx context.Context) (*gh.API, error) { return s.repoAPI(ctx, t, commandPermissions) }
	if !command {
		_, status, detail, err := s.queueSaid(ctx, t, said{Number: number, Comment: c, OnLine: reviewComment, API: client})
		return status, detail, err
	}
	api, err := client(ctx)
	if err != nil {
		return "", "", err
	}
	// A review runs the pull request's code on a runner, so asking for one
	// takes the same access as pushing to the repository.
	if ok, _, err := s.mayAsk(ctx, t, api, c.User.Login); err != nil {
		return "", "", err
	} else if !ok {
		return store.DeliveryIgnored, fmt.Sprintf("%s: %s cannot start a review; it takes write access to the repository", label, author), nil
	}
	return s.queueCommand(ctx, t, api, reviewCommandRequest{
		Number: number, Note: note, Author: author, CommentID: c.ID, ReviewComment: reviewComment,
	})
}

// reviewCommandRequest is a review asked for in a comment or with a label, by
// someone already found to be allowed to.
type reviewCommandRequest struct {
	Number int
	Note   string
	// Author is who asked, as "@login".
	Author    string
	CommentID int64
	// ReviewComment says the comment is on a line of the diff rather than on
	// the conversation.
	ReviewComment bool
	// Label is the label that asked, when it was not a comment. CommentID is
	// then 0.
	Label string
}

// queueCommand queues the review a comment or a label asked for and returns
// the delivery status and detail to record. It is shared by comments that
// arrive by webhook and what is found by polling.
func (s *Server) queueCommand(ctx context.Context, t *store.RepositoryTarget, api *gh.API, req reviewCommandRequest) (string, string, error) {
	number, note, author := req.Number, req.Note, req.Author
	label := "pull request #" + strconv.Itoa(number)
	pr, err := api.GetPullRequest(ctx, t.Repository.FullName, number)
	if err != nil {
		return "", "", err
	}
	if pr.State != "open" {
		return store.DeliveryIgnored, label + ": the pull request is " + pr.State, nil
	}
	if pr.Head.SHA == "" || pr.Base.SHA == "" {
		return store.DeliveryIgnored, label + ": the pull request has no commits", nil
	}
	cfg, _, err := s.resolveConfig(ctx, t, pr)
	if err != nil {
		return "", "", err
	}
	cfg.Note, cfg.NoteAuthor = note, author
	trigger := store.TriggerComment
	if req.Label != "" {
		trigger = store.TriggerLabel
	}
	run, _, err := s.queueRun(ctx, t, pr, cfg, trigger)
	if err != nil {
		return "", "", err
	}
	if req.Label != "" {
		// There is no comment to react to.
		_ = s.store.AppendRunLog(ctx, run.ID, "phase", fmt.Sprintf("Requested by %s with the label %q", author, req.Label))
		return store.DeliveryProcessed, fmt.Sprintf("%s: review queued, %s applied the label %q", label, author, req.Label), nil
	}
	_ = s.store.AppendRunLog(ctx, run.ID, "phase", "Requested by "+author+" in a comment")
	// Tells the commenter the command was seen. A courtesy: failing to react
	// does not affect the run.
	s.background(func(ctx context.Context) {
		if err := api.ReactToComment(ctx, t.Repository.FullName, req.CommentID, req.ReviewComment, "eyes"); err != nil {
			s.log.Warn("could not react to the review command", "repository", t.Repository.FullName, "error", err)
		}
	})
	return store.DeliveryProcessed, fmt.Sprintf("%s: review queued at the request of %s", label, author), nil
}
