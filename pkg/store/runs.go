package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/faros-dev/faros/pkg/version"
)

// Run statuses.
const (
	RunQueued     = "queued"
	RunRunning    = "running"
	RunSucceeded  = "succeeded"
	RunFailed     = "failed"
	RunCancelled  = "cancelled"
	RunSuperseded = "superseded"
)

// Run triggers.
const (
	TriggerWebhook = "webhook"
	TriggerManual  = "manual"
	TriggerRetry   = "retry"
	// TriggerComment is a comment on the pull request: "/review" for a review,
	// one that mentions the reviewer for a follow-up.
	TriggerComment = "comment"
	// TriggerLabel is a label put on the pull request to ask for a review.
	TriggerLabel = "label"
	// TriggerSchedule is a digest's schedule coming round.
	TriggerSchedule = "schedule"
)

// Run kinds.
const (
	// KindReview is a review of a pull request at one commit.
	KindReview = "review"
	// KindFollowUp is the reviewer's answer to something said to it on a pull
	// request: a reply in the thread of one of its comments, or a comment on
	// the conversation, either mentioning it. It has no findings and no status
	// check: Summary holds the answer and ReviewURL the link to it.
	KindFollowUp = "follow_up"
	// KindIteration is work on a pull request the reviewer opened: see
	// OwnedPullRequest. Its Summary and ReviewURL are a follow-up's.
	KindIteration = "iteration"
	// KindDigest is a message about what needs a person in the repositories
	// a digest watches; see Digest. It has no repository and no checkout:
	// DigestEvents is what the harness was given, Summary the message it
	// wrote.
	KindDigest = "digest"
)

// MaxRunAttempts is how many times a run is handed to a runner before it is
// failed. Attempts are used up by runners disconnecting mid-run.
const MaxRunAttempts = 3

// DigestRunnerRelease is the first release whose runner knows the digest job
// kind. An older runner would take a digest run for a review and fail it, so
// the dispatcher leaves digest runs to runners at least this new; a version
// that is not a release, such as a development build, counts as new.
var DigestRunnerRelease = [3]int{0, 0, 16}

// Run is one review of one pull request at one commit, or a follow-up to one.
type Run struct {
	ID string
	// Kind is KindReview or KindFollowUp.
	Kind string
	// ThreadCommentID is the provider's ID of the comment that started the
	// thread a follow-up answers in, and ReplyCommentID that of the reply it
	// answers. Both are 0 for a review.
	ThreadCommentID int64
	ReplyCommentID  int64
	// Conversation says a follow-up was asked for on the pull request's
	// conversation and is answered there, not in a thread on a line.
	Conversation bool
	// OwnedPRID is the pull request of the reviewer's own that the run
	// opened or worked on, if any.
	OwnedPRID *string
	// FollowUpID is the follow-up the run does, once the pull request it
	// waited for is merged, if it is such a run.
	FollowUpID *string
	// AskedBy is who asked for the run in a comment, as "@login".
	AskedBy string
	OrgID   string
	// RepositoryID and Repository are empty for a digest, which has none.
	RepositoryID string
	Repository   string // owner/name
	// DigestID is the digest a KindDigest run produces a message for, and
	// DigestName its name. DigestEvents is the JSON list of events the
	// harness was given and DigestCursor how far they were read.
	DigestID     *string
	DigestName   string
	DigestEvents []byte
	// DigestMemory is what the look learned, as JSON digest items, to be
	// remembered once the message is sent. DigestMessage is the message the
	// run wrote, line by line as JSON; see the digest_message migration.
	DigestMemory  []byte
	DigestMessage []byte
	DigestCursor  *time.Time
	PRNumber      int32
	PRTitle       string
	PRURL         string
	HeadSHA       string
	BaseSHA       string
	HeadRef       string
	BaseRef       string
	// BackportTo is the branch a backport brings a merged pull request's
	// change to; empty for any other run. HeadSHA is then the head of that
	// branch, BaseSHA the commit the pull request went in as, which the
	// runner cherry-picks into the checkout, and PRHeadSHA the pull
	// request's own last commit, from which the runner reads the change
	// when the merge was a squash or a rebase.
	BackportTo   string
	PRHeadSHA    string
	Trigger      string
	Status       string
	StatusDetail string
	Harness      string
	Prompt       string
	RunnerID     *string
	RunnerName   string
	Attempts     int32
	Summary      string
	ReviewURL    string
	CheckRunID   string
	FindingCount int32
	// Configuration snapshot taken when the run was queued.
	RuleName      string
	PromptName    string
	PromptVersion int32
	SkillNames    []string
	RunnerLabels  []string
	// PickedRunnerIDs limits the run to these runners; empty means any.
	// PickedRunnerNames are their names when the run was queued.
	PickedRunnerIDs   []string
	PickedRunnerNames []string
	Skills            []SkillSnapshot
	// ModelCredentialID is nil when the run uses the runner's own login, and
	// also when the credential it was queued with has since been deleted, in
	// which case ModelCredentialName is still set.
	ModelCredentialID   *string
	ModelCredentialName string
	// ModelCredentialSource says where the credential came from; see the
	// Credential* constants.
	ModelCredentialSource string
	CreatedAt             time.Time
	StartedAt             *time.Time
	FinishedAt            *time.Time
}

// Active reports whether the run is still waiting or in progress.
func (r *Run) Active() bool { return r.Status == RunQueued || r.Status == RunRunning }

const runCols = `u.id, u.org_id, coalesce(u.repository_id::text, ''), coalesce(p.full_name, ''), u.pr_number, u.pr_title, u.pr_url, u.head_sha, u.base_sha,
	u.head_ref, u.base_ref, u.trigger, u.status, u.status_detail, u.harness, u.prompt, u.runner_id, u.runner_name,
	u.attempts, u.summary, u.review_url, u.check_run_id,
	(SELECT count(*) FROM findings f WHERE f.run_id=u.id), u.rule_name, u.prompt_name, u.prompt_version,
	u.skill_names, u.runner_labels, u.skills, u.model_credential_id, u.model_credential_name,
	u.created_at, u.started_at, u.finished_at, u.kind, u.thread_comment_id, u.reply_comment_id,
	u.conversation, u.owned_pr_id, u.asked_by, u.picked_runner_ids::text[], u.picked_runner_names,
	u.model_credential_source, u.digest_id, coalesce(d.name, ''), u.digest_events, u.digest_cursor, u.digest_memory,
	u.digest_message, u.follow_up_id, u.backport_to, u.pr_head_sha`

const runFrom = ` FROM runs u LEFT JOIN repositories p ON p.id=u.repository_id LEFT JOIN digests d ON d.id=u.digest_id `

func scanRun(row pgx.Row) (*Run, error) {
	var r Run
	if err := row.Scan(&r.ID, &r.OrgID, &r.RepositoryID, &r.Repository, &r.PRNumber, &r.PRTitle, &r.PRURL, &r.HeadSHA,
		&r.BaseSHA, &r.HeadRef, &r.BaseRef, &r.Trigger, &r.Status, &r.StatusDetail, &r.Harness, &r.Prompt, &r.RunnerID,
		&r.RunnerName, &r.Attempts, &r.Summary, &r.ReviewURL, &r.CheckRunID, &r.FindingCount, &r.RuleName,
		&r.PromptName, &r.PromptVersion, &r.SkillNames, &r.RunnerLabels, &r.Skills, &r.ModelCredentialID,
		&r.ModelCredentialName, &r.CreatedAt,
		&r.StartedAt, &r.FinishedAt, &r.Kind, &r.ThreadCommentID, &r.ReplyCommentID,
		&r.Conversation, &r.OwnedPRID, &r.AskedBy, &r.PickedRunnerIDs, &r.PickedRunnerNames,
		&r.ModelCredentialSource, &r.DigestID, &r.DigestName, &r.DigestEvents, &r.DigestCursor, &r.DigestMemory,
		&r.DigestMessage, &r.FollowUpID, &r.BackportTo, &r.PRHeadSHA); err != nil {
		return nil, mapErr(err)
	}
	return &r, nil
}

func collectRuns(rows pgx.Rows, err error) ([]*Run, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Run, error) { return scanRun(row) })
}

// NewRun is what is needed to queue a run.
type NewRun struct {
	// Kind is KindReview when empty. A follow-up also names its thread and
	// the reply it answers; see Run.
	Kind            string
	ThreadCommentID int64
	ReplyCommentID  int64
	Conversation    bool
	OwnedPRID       *string
	// FollowUpID marks a run that does a follow-up after a merge; see Run.
	// Such a run neither replaces nor is replaced by another.
	FollowUpID *string
	AskedBy    string
	OrgID      string
	// RepositoryID is empty for a KindDigest run, which names a digest
	// instead; see Run.
	RepositoryID string
	DigestID     *string
	DigestEvents []byte
	DigestMemory []byte
	DigestCursor *time.Time
	PRNumber     int32
	PRTitle      string
	PRURL        string
	HeadSHA      string
	BaseSHA      string
	HeadRef      string
	BaseRef      string
	// BackportTo and PRHeadSHA mark a backport; see Run.
	BackportTo string
	PRHeadSHA  string
	Trigger    string
	Harness    string
	Prompt     string
	// Configuration snapshot; see Run.
	RuleName      string
	PromptName    string
	PromptVersion int32
	RunnerLabels  []string
	// See Run.
	PickedRunnerIDs   []string
	PickedRunnerNames []string
	Skills            []SkillSnapshot
	// ModelCredentialID is nil for the runner's own login.
	ModelCredentialID   *string
	ModelCredentialName string
	// CredentialRule or CredentialDefault, or empty without a credential.
	ModelCredentialSource string
}

// QueueRun queues a review and retires whatever was still active for the same
// pull request, so a pull request never has two reviews in flight.
//
// If an active run already covers the same commit, a webhook does not queue a
// second one: created is false and the existing run is returned. superseded
// lists the runs that were retired; running ones still need to be stopped by
// the caller.
//
// Follow-ups are kept apart from reviews: neither retires the other. A
// follow-up retires only an earlier one in the same thread, which it covers,
// since it is given the whole thread. A run that does a follow-up after a
// merge (FollowUpID) is a thread of its own: it retires nothing and nothing
// retires it.
func (s *Store) QueueRun(ctx context.Context, n NewRun) (run *Run, created bool, superseded []*Run, err error) {
	if n.Kind == "" {
		n.Kind = KindReview
	}
	replaced := "replaced by a run for a newer commit"
	switch n.Kind {
	case KindFollowUp:
		replaced = "replaced by a follow-up for a newer reply in the thread"
	case KindIteration:
		replaced = "replaced by a newer iteration"
	case KindDigest:
		replaced = "replaced by a newer digest"
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// Serialise queueing per pull request, or per digest.
		lockKey := fmt.Sprintf("%s#%d", n.RepositoryID, n.PRNumber)
		if n.DigestID != nil {
			lockKey = "digest:" + *n.DigestID
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, lockKey); err != nil {
			return err
		}
		var active []*Run
		var err error
		switch {
		case n.DigestID != nil:
			active, err = collectRuns(tx.Query(ctx, `SELECT `+runCols+runFrom+
				`WHERE u.digest_id=$1 AND u.status IN ('queued','running') ORDER BY u.created_at`, *n.DigestID))
		case n.FollowUpID != nil:
			// Nothing to retire: see above.
		default:
			active, err = collectRuns(tx.Query(ctx, `SELECT `+runCols+runFrom+
				`WHERE u.repository_id=$1 AND u.pr_number=$2 AND u.kind=$3 AND u.thread_comment_id=$4
					AND u.follow_up_id IS NULL AND u.status IN ('queued','running') ORDER BY u.created_at`,
				n.RepositoryID, n.PRNumber, n.Kind, n.ThreadCommentID))
		}
		if err != nil {
			return err
		}
		if n.Kind == KindReview && n.Trigger == TriggerWebhook {
			for _, a := range active {
				if a.HeadSHA == n.HeadSHA {
					run = a
					return nil
				}
			}
		}
		for _, a := range active {
			if _, err := tx.Exec(ctx, `UPDATE runs SET status='superseded', finished_at=now(),
				status_detail=$2 WHERE id=$1`, a.ID, replaced); err != nil {
				return err
			}
			superseded = append(superseded, a)
		}
		var id string
		if err := tx.QueryRow(ctx, `
			INSERT INTO runs (org_id, repository_id, pr_number, pr_title, pr_url, head_sha, base_sha, head_ref, base_ref,
				trigger, harness, prompt, status_detail, rule_name, prompt_name, prompt_version, skill_names,
				runner_labels, skills, model_credential_id, model_credential_name, kind, thread_comment_id,
				reply_comment_id, conversation, owned_pr_id, asked_by, picked_runner_ids, picked_runner_names,
				model_credential_source, digest_id, digest_events, digest_cursor, digest_memory, follow_up_id,
				backport_to, pr_head_sha)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'waiting for a runner',$13,$14,$15,$16,$17,$18,$19,$20,
				$21,$22,$23,$24,$25,$26,$27::uuid[],$28,$29,$30,$31,$32,$33,$34,$35,$36) RETURNING id`,
			n.OrgID, nullableID(n.RepositoryID), n.PRNumber, n.PRTitle, n.PRURL, n.HeadSHA, n.BaseSHA, n.HeadRef, n.BaseRef,
			n.Trigger, n.Harness, n.Prompt, n.RuleName, n.PromptName, n.PromptVersion, skillNames(n.Skills),
			nonNil(n.RunnerLabels), nonNilSkills(n.Skills), n.ModelCredentialID, n.ModelCredentialName,
			n.Kind, n.ThreadCommentID, n.ReplyCommentID, n.Conversation, n.OwnedPRID, n.AskedBy,
			nonNil(n.PickedRunnerIDs), nonNil(n.PickedRunnerNames), n.ModelCredentialSource, n.DigestID,
			n.DigestEvents, n.DigestCursor, n.DigestMemory, n.FollowUpID, n.BackportTo, n.PRHeadSHA).Scan(&id); err != nil {
			return mapErr(err)
		}
		created = true
		run, err = scanRun(tx.QueryRow(ctx, `SELECT `+runCols+runFrom+`WHERE u.id=$1`, id))
		return err
	})
	return run, created, superseded, err
}

// ClaimRun hands the oldest claimable queued run to a runner and marks it
// running. Only runners in connectedRunnerIDs are considered: those are the
// ones whose tunnel this server holds. It returns nil when nothing can start,
// after recording on each waiting run why it is still waiting.
func (s *Store) ClaimRun(ctx context.Context, connectedRunnerIDs []string) (*Run, error) {
	var claimed *Run
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// Which connected runners may take a digest run is decided here, from
		// the version each reported, rather than in SQL on an unchecked string.
		versions, err := tx.Query(ctx, `SELECT id, version FROM runners WHERE id = ANY($1::uuid[])`, connectedRunnerIDs)
		if err != nil {
			return err
		}
		digestFit := []string{}
		for versions.Next() {
			var id, v string
			if err := versions.Scan(&id, &v); err != nil {
				versions.Close()
				return err
			}
			if version.AtLeast(v, DigestRunnerRelease) {
				digestFit = append(digestFit, id)
			}
		}
		versions.Close()
		if err := versions.Err(); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, org_id, harness, status_detail, runner_labels,
				picked_runner_ids::text[], picked_runner_names, kind FROM runs
			WHERE status='queued' ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 50`)
		if err != nil {
			return err
		}
		type queued struct {
			id, orgID, harness, detail, kind string
			labels, picked, pickedNames      []string
		}
		waiting, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (queued, error) {
			var q queued
			err := row.Scan(&q.id, &q.orgID, &q.harness, &q.detail, &q.labels, &q.picked, &q.pickedNames, &q.kind)
			return q, err
		})
		if err != nil {
			return err
		}
		for _, q := range waiting {
			var runnerID, runnerName *string
			var online, picked, capable, labelled, fit, orgRunning, orgLimit int
			// One query answers both "which runner" and "if none, why". A
			// runner fits a digest run only from the release that knows the
			// kind (digestFit above).
			err := tx.QueryRow(ctx, `
				WITH online AS (
					SELECT r.id, r.name, r.max_parallel, $3 = ANY(r.harnesses) AS capable,
						r.labels @> $4::text[] AS labelled,
						($6 <> 'digest' OR r.id = ANY($7::uuid[])) AS fit,
						(SELECT count(*) FROM runs x WHERE x.runner_id=r.id AND x.status='running') AS busy
					FROM runners r WHERE r.org_id=$1 AND r.id = ANY($2::uuid[])
				), mine AS (
					-- A run started for particular runners sees only those.
					SELECT * FROM online WHERE cardinality($5::uuid[]) = 0 OR id = ANY($5::uuid[])
				), pick AS (
					SELECT id, name FROM mine WHERE capable AND labelled AND fit AND busy < max_parallel ORDER BY busy, name LIMIT 1
				)
				SELECT (SELECT id FROM pick), (SELECT name FROM pick), (SELECT count(*) FROM online),
					(SELECT count(*) FROM mine), (SELECT count(*) FROM mine WHERE capable),
					(SELECT count(*) FROM mine WHERE capable AND labelled),
					(SELECT count(*) FROM mine WHERE capable AND labelled AND fit),
					(SELECT count(*) FROM runs x WHERE x.org_id=$1 AND x.status='running'),
					(SELECT max_concurrent_runs FROM orgs WHERE id=$1)`,
				q.orgID, connectedRunnerIDs, q.harness, nonNil(q.labels), nonNil(q.picked), q.kind, digestFit).Scan(
				&runnerID, &runnerName, &online, &picked, &capable, &labelled, &fit, &orgRunning, &orgLimit)
			if err != nil {
				return err
			}
			reason := ""
			switch {
			case online == 0:
				reason = "no runner online"
			case picked == 0:
				reason = "none of the runners picked for this run is online: " + strings.Join(q.pickedNames, ", ")
			case capable == 0:
				reason = "no online runner has the " + q.harness + " harness"
			case labelled == 0:
				reason = "no online runner has the labels " + strings.Join(q.labels, ", ")
			case fit == 0:
				reason = fmt.Sprintf("no online runner is new enough for digests (v%d.%d.%d or later); upgrade one",
					DigestRunnerRelease[0], DigestRunnerRelease[1], DigestRunnerRelease[2])
			case runnerID == nil && len(q.picked) > 0 && orgRunning < orgLimit:
				reason = "the runners picked for this run are busy"
			case orgRunning >= orgLimit:
				reason = "organization concurrency limit reached"
			case runnerID == nil:
				reason = "all runners are busy"
			}
			if reason != "" {
				if reason != q.detail {
					if _, err := tx.Exec(ctx, `UPDATE runs SET status_detail=$2 WHERE id=$1`, q.id, reason); err != nil {
						return err
					}
				}
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE runs SET status='running', status_detail='', runner_id=$2, runner_name=$3,
				attempts=attempts+1, started_at=now() WHERE id=$1`, q.id, *runnerID, *runnerName); err != nil {
				return err
			}
			claimed, err = scanRun(tx.QueryRow(ctx, `SELECT `+runCols+runFrom+`WHERE u.id=$1`, q.id))
			return err
		}
		return nil
	})
	return claimed, err
}

// RequeueRun puts a running run back in the queue after its runner went away,
// or fails it once it has used up its attempts. It reports the resulting
// status, or "" if the run was no longer running.
func (s *Store) RequeueRun(ctx context.Context, id, reason string) (string, error) {
	var status string
	err := s.pool.QueryRow(ctx, `
		UPDATE runs SET
			status = CASE WHEN attempts >= $3 THEN 'failed' ELSE 'queued' END,
			status_detail = CASE WHEN attempts >= $3 THEN $2 || '; gave up after ' || attempts || ' attempts' ELSE $2 || '; waiting to retry' END,
			finished_at = CASE WHEN attempts >= $3 THEN now() ELSE NULL END,
			runner_id = NULL, started_at = NULL
		WHERE id=$1 AND status='running' RETURNING status`, id, reason, MaxRunAttempts).Scan(&status)
	if err == pgx.ErrNoRows {
		return "", nil
	}
	return status, mapErr(err)
}

// Where a run's model credential came from. A rule's credential stays with
// the run; the other two give way to the credential of the runner that takes
// the run.
const (
	CredentialRule    = "rule"
	CredentialDefault = "default"
	CredentialRunner  = "runner"
)

// SetRunModelCredential records the credential a run uses on the runner that
// took it. A nil id with an empty name means the runner's own login.
func (s *Store) SetRunModelCredential(ctx context.Context, runID string, id *string, name, source string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET model_credential_id=$2, model_credential_name=$3,
		model_credential_source=$4 WHERE id=$1`, runID, id, name, source)
	return mapErr(err)
}

// RequeueOrphanedRuns requeues every running run. Called at startup: a run
// cannot survive the server that was streaming it, because resuming a run's
// stream is not implemented.
func (s *Store) RequeueOrphanedRuns(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE runs SET status='queued', runner_id=NULL, started_at=NULL,
		status_detail='the server restarted; waiting to retry' WHERE status='running'`)
	return tag.RowsAffected(), mapErr(err)
}

// ExpireQueuedRuns fails runs that have waited for a runner longer than their
// org allows, and returns them so their status checks can be completed.
func (s *Store) ExpireQueuedRuns(ctx context.Context) ([]*Run, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE runs u SET status='failed', finished_at=now(),
			status_detail='gave up after waiting ' || round(extract(epoch FROM now() - u.created_at) / 60) || ' minutes for a runner (' || u.status_detail || ')'
		FROM orgs o
		WHERE o.id=u.org_id AND u.status='queued' AND u.created_at < now() - make_interval(secs => o.queue_timeout_seconds)
		RETURNING u.id, u.org_id`)
	if err != nil {
		return nil, mapErr(err)
	}
	type key struct{ id, orgID string }
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (key, error) {
		var k key
		err := row.Scan(&k.id, &k.orgID)
		return k, err
	})
	if err != nil {
		return nil, err
	}
	expired := make([]*Run, 0, len(keys))
	for _, k := range keys {
		if run, err := s.GetRun(ctx, k.orgID, k.id); err == nil {
			expired = append(expired, run)
		}
	}
	return expired, nil
}

// FindingRow is a finding as stored.
type FindingRow struct {
	Path       string
	StartLine  int32
	EndLine    int32
	Severity   string
	Body       string
	Suggestion string
	Inline     bool
}

// FinishRun records the outcome of a running run together with its findings.
// It reports false, and changes nothing, if the run is no longer running: it
// was cancelled or superseded while the review was being produced.
func (s *Store) FinishRun(ctx context.Context, id, status, detail, summary, reviewURL string, findings []FindingRow) (bool, error) {
	finished := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE runs SET status=$2, status_detail=$3, summary=$4, review_url=$5, finished_at=now()
			WHERE id=$1 AND status='running'`, id, status, detail, summary, reviewURL)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		finished = true
		for i, f := range findings {
			if _, err := tx.Exec(ctx, `INSERT INTO findings (run_id, idx, path, start_line, end_line, severity, body, suggestion, inline)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
				id, i, f.Path, f.StartLine, f.EndLine, f.Severity, f.Body, f.Suggestion, f.Inline); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
	return finished, err
}

// SetRunDigestMessage keeps the message a digest run wrote, as JSON.
func (s *Store) SetRunDigestMessage(ctx context.Context, id string, message []byte) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET digest_message=$2 WHERE id=$1`, id, message)
	return mapErr(err)
}

// RunStillRunning reports whether a run has not been cancelled or superseded.
func (s *Store) RunStillRunning(ctx context.Context, id string) (bool, error) {
	var running bool
	err := s.pool.QueryRow(ctx, `SELECT status='running' FROM runs WHERE id=$1`, id).Scan(&running)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	return running, mapErr(err)
}

// CancelRun stops an active run of an org. A run that already ended yields
// ErrConflict.
func (s *Store) CancelRun(ctx context.Context, orgID, id string) (*Run, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE runs SET status='cancelled', status_detail='cancelled', finished_at=now()
		WHERE org_id=$1 AND id=$2 AND status IN ('queued','running')`, orgID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	run, err := s.GetRun(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return run, ErrConflict
	}
	return run, nil
}

// DeleteRun removes a run of an org with its log and findings. A run that is
// not there yields ErrNotFound.
func (s *Store) DeleteRun(ctx context.Context, orgID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM runs WHERE org_id=$1 AND id=$2`, orgID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetRunCheck remembers the provider's status check for a run.
func (s *Store) SetRunCheck(ctx context.Context, id, checkRunID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET check_run_id=$2 WHERE id=$1`, id, checkRunID)
	return mapErr(err)
}

// GetRun returns one run of an org.
func (s *Store) GetRun(ctx context.Context, orgID, id string) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+runFrom+`WHERE u.org_id=$1 AND u.id=$2`, orgID, id))
}

// ListDigestRuns lists the runs of one digest of an org, newest first.
func (s *Store) ListDigestRuns(ctx context.Context, orgID, digestID string, limit int) ([]*Run, error) {
	return collectRuns(s.pool.Query(ctx, `SELECT `+runCols+runFrom+
		`WHERE u.org_id=$1 AND u.digest_id=$2 ORDER BY u.created_at DESC LIMIT $3`, orgID, digestID, limit))
}

// nullableID is a uuid column's value for an ID that may be empty.
func nullableID(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

// ListRuns lists an org's runs, newest first, optionally for one repository.
func (s *Store) ListRuns(ctx context.Context, orgID, repositoryID string, limit int) ([]*Run, error) {
	if repositoryID != "" {
		return collectRuns(s.pool.Query(ctx, `SELECT `+runCols+runFrom+
			`WHERE u.org_id=$1 AND u.repository_id=$2 ORDER BY u.created_at DESC LIMIT $3`, orgID, repositoryID, limit))
	}
	return collectRuns(s.pool.Query(ctx, `SELECT `+runCols+runFrom+
		`WHERE u.org_id=$1 ORDER BY u.created_at DESC LIMIT $2`, orgID, limit))
}

// PullRequestReviewed reports whether a review of the pull request was ever
// posted, which is what there has to be before anyone can reply to it.
func (s *Store) PullRequestReviewed(ctx context.Context, repositoryID string, prNumber int32) (bool, error) {
	var reviewed bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runs
		WHERE repository_id=$1 AND pr_number=$2 AND kind='review' AND review_url <> '')`,
		repositoryID, prNumber).Scan(&reviewed)
	return reviewed, mapErr(err)
}

// ReviewRun returns the run that posted a review, by the ID the provider gave
// that review. This is how a comment is recognised as the reviewer's own: its
// review is one a run posted. The link stored on the run ends in the ID.
func (s *Store) ReviewRun(ctx context.Context, repositoryID string, prNumber int32, reviewID int64) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+runFrom+
		`WHERE u.repository_id=$1 AND u.pr_number=$2 AND u.kind='review'
			AND u.review_url LIKE '%#pullrequestreview-' || $3
		ORDER BY u.created_at DESC LIMIT 1`, repositoryID, prNumber, strconv.FormatInt(reviewID, 10)))
}

// LatestReview returns the newest review of a pull request, at headSHA when
// that is not empty. A review counts whatever became of it.
func (s *Store) LatestReview(ctx context.Context, repositoryID string, prNumber int32, headSHA string) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+runFrom+
		`WHERE u.repository_id=$1 AND u.pr_number=$2 AND u.kind='review' AND ($3='' OR u.head_sha=$3)
		ORDER BY u.created_at DESC LIMIT 1`, repositoryID, prNumber, headSHA))
}

// LatestFinishedReview returns the newest review of a pull request that
// finished and posted, whatever became of the runs after it: a review that
// was cancelled or superseded by a push said nothing to anyone.
func (s *Store) LatestFinishedReview(ctx context.Context, repositoryID string, prNumber int32) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+runFrom+
		`WHERE u.repository_id=$1 AND u.pr_number=$2 AND u.kind='review' AND u.status=$3
		ORDER BY u.created_at DESC LIMIT 1`, repositoryID, prNumber, RunSucceeded))
}

// SetRunOwnedPR records the pull request of the reviewer's own that a run
// opened.
func (s *Store) SetRunOwnedPR(ctx context.Context, runID, ownedID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET owned_pr_id=$2 WHERE id=$1`, runID, ownedID)
	return mapErr(err)
}

// ListFindings returns a run's findings in the order they were stored.
func (s *Store) ListFindings(ctx context.Context, runID string) ([]FindingRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT path, start_line, end_line, severity, body, suggestion, inline
		FROM findings WHERE run_id=$1 ORDER BY idx`, runID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (FindingRow, error) {
		var f FindingRow
		err := row.Scan(&f.Path, &f.StartLine, &f.EndLine, &f.Severity, &f.Body, &f.Suggestion, &f.Inline)
		return f, err
	})
}

// LogEntry is one line of a run's log.
type LogEntry struct {
	Seq       int64
	Kind      string
	Text      string
	CreatedAt time.Time
}

// AppendRunLog adds a line to a run's log. Each run has a single writer.
func (s *Store) AppendRunLog(ctx context.Context, runID, kind, text string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO run_log (run_id, seq, kind, text)
		SELECT $1, coalesce(max(seq), 0) + 1, $2, $3 FROM run_log WHERE run_id=$1`, runID, kind, text)
	return mapErr(err)
}

// ListRunLog returns log lines after a sequence number.
func (s *Store) ListRunLog(ctx context.Context, runID string, afterSeq int64, limit int) ([]LogEntry, error) {
	rows, err := s.pool.Query(ctx, `SELECT seq, kind, text, created_at FROM run_log
		WHERE run_id=$1 AND seq > $2 ORDER BY seq LIMIT $3`, runID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (LogEntry, error) {
		var e LogEntry
		err := row.Scan(&e.Seq, &e.Kind, &e.Text, &e.CreatedAt)
		return e, err
	})
}

// RepositoryTarget is everything needed to act on a repository at its
// provider.
type RepositoryTarget struct {
	Repository   Repository
	Installation Installation
	Connection   *Connection
	OrgSlug      string
}

// RepositoryTarget loads a repository of an org with its installation and
// connection.
func (s *Store) RepositoryTarget(ctx context.Context, orgID, repositoryID string) (*RepositoryTarget, error) {
	repo, err := scanRepository(s.pool.QueryRow(ctx, `SELECT `+repositoryCols+repositoryFrom+`WHERE r.org_id=$1 AND r.id=$2`, orgID, repositoryID))
	if err != nil {
		return nil, err
	}
	inst, err := s.GetInstallation(ctx, orgID, repo.InstallationID)
	if err != nil {
		return nil, err
	}
	conn, err := s.Connection(ctx, inst.ConnectionID)
	if err != nil {
		return nil, err
	}
	t := &RepositoryTarget{Repository: *repo, Installation: *inst, Connection: conn}
	if err := s.pool.QueryRow(ctx, `SELECT slug FROM orgs WHERE id=$1`, orgID).Scan(&t.OrgSlug); err != nil {
		return nil, mapErr(err)
	}
	return t, nil
}

// RepositoryByExternalID finds a repository of an installation by the
// provider's ID.
func (s *Store) RepositoryByExternalID(ctx context.Context, installationID, externalID string) (*Repository, error) {
	return scanRepository(s.pool.QueryRow(ctx, `SELECT `+repositoryCols+repositoryFrom+
		`WHERE r.installation_id=$1 AND r.external_id=$2`, installationID, externalID))
}
