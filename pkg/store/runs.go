package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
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
	// TriggerComment is a "/review" comment on the pull request.
	TriggerComment = "comment"
)

// MaxRunAttempts is how many times a run is handed to a runner before it is
// failed. Attempts are used up by runners disconnecting mid-run.
const MaxRunAttempts = 3

// Run is one review of one pull request at one commit.
type Run struct {
	ID           string
	OrgID        string
	RepositoryID string
	Repository   string // owner/name
	PRNumber     int32
	PRTitle      string
	PRURL        string
	HeadSHA      string
	BaseSHA      string
	HeadRef      string
	BaseRef      string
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
	Skills        []SkillSnapshot
	// ModelCredentialID is nil when the run uses the runner's own login, and
	// also when the credential it was queued with has since been deleted, in
	// which case ModelCredentialName is still set.
	ModelCredentialID   *string
	ModelCredentialName string
	CreatedAt           time.Time
	StartedAt           *time.Time
	FinishedAt          *time.Time
}

// Active reports whether the run is still waiting or in progress.
func (r *Run) Active() bool { return r.Status == RunQueued || r.Status == RunRunning }

const runCols = `u.id, u.org_id, u.repository_id, p.full_name, u.pr_number, u.pr_title, u.pr_url, u.head_sha, u.base_sha,
	u.head_ref, u.base_ref, u.trigger, u.status, u.status_detail, u.harness, u.prompt, u.runner_id, u.runner_name,
	u.attempts, u.summary, u.review_url, u.check_run_id,
	(SELECT count(*) FROM findings f WHERE f.run_id=u.id), u.rule_name, u.prompt_name, u.prompt_version,
	u.skill_names, u.runner_labels, u.skills, u.model_credential_id, u.model_credential_name,
	u.created_at, u.started_at, u.finished_at`

const runFrom = ` FROM runs u JOIN repositories p ON p.id=u.repository_id `

func scanRun(row pgx.Row) (*Run, error) {
	var r Run
	if err := row.Scan(&r.ID, &r.OrgID, &r.RepositoryID, &r.Repository, &r.PRNumber, &r.PRTitle, &r.PRURL, &r.HeadSHA,
		&r.BaseSHA, &r.HeadRef, &r.BaseRef, &r.Trigger, &r.Status, &r.StatusDetail, &r.Harness, &r.Prompt, &r.RunnerID,
		&r.RunnerName, &r.Attempts, &r.Summary, &r.ReviewURL, &r.CheckRunID, &r.FindingCount, &r.RuleName,
		&r.PromptName, &r.PromptVersion, &r.SkillNames, &r.RunnerLabels, &r.Skills, &r.ModelCredentialID,
		&r.ModelCredentialName, &r.CreatedAt,
		&r.StartedAt, &r.FinishedAt); err != nil {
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
	OrgID        string
	RepositoryID string
	PRNumber     int32
	PRTitle      string
	PRURL        string
	HeadSHA      string
	BaseSHA      string
	HeadRef      string
	BaseRef      string
	Trigger      string
	Harness      string
	Prompt       string
	// Configuration snapshot; see Run.
	RuleName      string
	PromptName    string
	PromptVersion int32
	RunnerLabels  []string
	Skills        []SkillSnapshot
	// ModelCredentialID is nil for the runner's own login.
	ModelCredentialID   *string
	ModelCredentialName string
}

// QueueRun queues a review and retires whatever was still active for the same
// pull request, so a pull request never has two reviews in flight.
//
// If an active run already covers the same commit, a webhook does not queue a
// second one: created is false and the existing run is returned. superseded
// lists the runs that were retired; running ones still need to be stopped by
// the caller.
func (s *Store) QueueRun(ctx context.Context, n NewRun) (run *Run, created bool, superseded []*Run, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// Serialise queueing per pull request.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, fmt.Sprintf("%s#%d", n.RepositoryID, n.PRNumber)); err != nil {
			return err
		}
		active, err := collectRuns(tx.Query(ctx, `SELECT `+runCols+runFrom+
			`WHERE u.repository_id=$1 AND u.pr_number=$2 AND u.status IN ('queued','running') ORDER BY u.created_at`,
			n.RepositoryID, n.PRNumber))
		if err != nil {
			return err
		}
		if n.Trigger == TriggerWebhook {
			for _, a := range active {
				if a.HeadSHA == n.HeadSHA {
					run = a
					return nil
				}
			}
		}
		for _, a := range active {
			if _, err := tx.Exec(ctx, `UPDATE runs SET status='superseded', finished_at=now(),
				status_detail='replaced by a run for a newer commit' WHERE id=$1`, a.ID); err != nil {
				return err
			}
			superseded = append(superseded, a)
		}
		var id string
		if err := tx.QueryRow(ctx, `
			INSERT INTO runs (org_id, repository_id, pr_number, pr_title, pr_url, head_sha, base_sha, head_ref, base_ref,
				trigger, harness, prompt, status_detail, rule_name, prompt_name, prompt_version, skill_names,
				runner_labels, skills, model_credential_id, model_credential_name)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'waiting for a runner',$13,$14,$15,$16,$17,$18,$19,$20) RETURNING id`,
			n.OrgID, n.RepositoryID, n.PRNumber, n.PRTitle, n.PRURL, n.HeadSHA, n.BaseSHA, n.HeadRef, n.BaseRef,
			n.Trigger, n.Harness, n.Prompt, n.RuleName, n.PromptName, n.PromptVersion, skillNames(n.Skills),
			nonNil(n.RunnerLabels), nonNilSkills(n.Skills), n.ModelCredentialID, n.ModelCredentialName).Scan(&id); err != nil {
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
		rows, err := tx.Query(ctx, `SELECT id, org_id, harness, status_detail, runner_labels FROM runs
			WHERE status='queued' ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 50`)
		if err != nil {
			return err
		}
		type queued struct {
			id, orgID, harness, detail string
			labels                     []string
		}
		waiting, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (queued, error) {
			var q queued
			err := row.Scan(&q.id, &q.orgID, &q.harness, &q.detail, &q.labels)
			return q, err
		})
		if err != nil {
			return err
		}
		for _, q := range waiting {
			var runnerID, runnerName *string
			var online, capable, labelled, orgRunning, orgLimit int
			// One query answers both "which runner" and "if none, why".
			err := tx.QueryRow(ctx, `
				WITH mine AS (
					SELECT r.id, r.name, r.max_parallel, $3 = ANY(r.harnesses) AS capable,
						r.labels @> $4::text[] AS labelled,
						(SELECT count(*) FROM runs x WHERE x.runner_id=r.id AND x.status='running') AS busy
					FROM runners r WHERE r.org_id=$1 AND r.id = ANY($2::uuid[])
				), pick AS (
					SELECT id, name FROM mine WHERE capable AND labelled AND busy < max_parallel ORDER BY busy, name LIMIT 1
				)
				SELECT (SELECT id FROM pick), (SELECT name FROM pick),
					(SELECT count(*) FROM mine), (SELECT count(*) FROM mine WHERE capable),
					(SELECT count(*) FROM mine WHERE capable AND labelled),
					(SELECT count(*) FROM runs x WHERE x.org_id=$1 AND x.status='running'),
					(SELECT max_concurrent_runs FROM orgs WHERE id=$1)`,
				q.orgID, connectedRunnerIDs, q.harness, nonNil(q.labels)).Scan(&runnerID, &runnerName, &online, &capable, &labelled, &orgRunning, &orgLimit)
			if err != nil {
				return err
			}
			reason := ""
			switch {
			case online == 0:
				reason = "no runner online"
			case capable == 0:
				reason = "no online runner has the " + q.harness + " harness"
			case labelled == 0:
				reason = "no online runner has the labels " + strings.Join(q.labels, ", ")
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

// SetRunCheck remembers the provider's status check for a run.
func (s *Store) SetRunCheck(ctx context.Context, id, checkRunID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runs SET check_run_id=$2 WHERE id=$1`, id, checkRunID)
	return mapErr(err)
}

// GetRun returns one run of an org.
func (s *Store) GetRun(ctx context.Context, orgID, id string) (*Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `SELECT `+runCols+runFrom+`WHERE u.org_id=$1 AND u.id=$2`, orgID, id))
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
