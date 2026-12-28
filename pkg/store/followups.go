package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// States of a follow-up that waits for a merge.
const (
	// FollowUpWaiting: the pull request it was asked on is not merged yet.
	FollowUpWaiting = "waiting"
	// FollowUpWorking: the pull request is merged and a run is making the
	// change.
	FollowUpWorking = "working"
	// FollowUpDone: a pull request was opened (OwnedPRID), or the run found
	// nothing left to do.
	FollowUpDone = "done"
	// FollowUpFailed: the run did not finish; StateDetail says why. Retrying
	// the run takes it up again.
	FollowUpFailed = "failed"
	// FollowUpDropped: the pull request was closed without being merged, or
	// a person dropped it.
	FollowUpDropped = "dropped"
)

// FollowUp is something the reviewer was asked to do once a pull request is
// merged: a change, made and opened as a pull request of the reviewer's own
// when the merge happens.
type FollowUp struct {
	ID           string
	OrgID        string
	RepositoryID string
	Repository   string // owner/name
	// PRNumber is the pull request it was asked on, whose merge it waits
	// for.
	PRNumber int32
	PRTitle  string
	PRURL    string
	// AskedBy is who asked, as "@login". Task is what is to be done, in the
	// reviewer's own words from when it was asked.
	AskedBy string
	Task    string
	// ThreadCommentID and Conversation say where it was asked, as on a Run,
	// so that the answer goes there.
	ThreadCommentID int64
	Conversation    bool
	// Unmerged marks a follow-up added on a pull request that was closed
	// without being merged: it does not wait for a merge that will not
	// come, and is done on the base branch at once.
	Unmerged bool
	// BackportTo is the branch a backport brings the pull request's change
	// to, once it is merged; empty for any other follow-up. A backport
	// checks that branch out instead of the base branch, and its pull
	// request targets it.
	BackportTo  string
	State       string
	StateDetail string
	// AskedRunID is the follow-up that recorded it, RunID the run that does
	// it, OwnedPRID the pull request that run opened.
	AskedRunID *string
	RunID      *string
	OwnedPRID  *string
	// IssueNumber is the issue that tracks it in the repository, 0 while
	// there is none; see FollowUpIssues on Repository. IssueNote says why
	// there is none, or is IssueOpening while one is being opened.
	// IssueSeenComment is the last comment on the issue that was read.
	IssueNumber      int32
	IssueURL         string
	IssueNote        string
	IssueSeenComment int64
	CheckedAt        *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

const followUpCols = `f.id, f.org_id, f.repository_id, p.full_name, f.pr_number, f.pr_title, f.pr_url, f.asked_by, f.task,
	f.thread_comment_id, f.conversation, f.unmerged, f.backport_to, f.state, f.state_detail, f.asked_run_id, f.run_id, f.owned_pr_id, f.issue_number,
	f.issue_url, f.issue_note, f.issue_seen_comment, f.checked_at, f.created_at, f.updated_at`

const followUpFrom = ` FROM follow_ups f JOIN repositories p ON p.id=f.repository_id `

func scanFollowUp(row pgx.Row) (*FollowUp, error) {
	var f FollowUp
	if err := row.Scan(&f.ID, &f.OrgID, &f.RepositoryID, &f.Repository, &f.PRNumber, &f.PRTitle, &f.PRURL, &f.AskedBy,
		&f.Task, &f.ThreadCommentID, &f.Conversation, &f.Unmerged, &f.BackportTo, &f.State, &f.StateDetail, &f.AskedRunID, &f.RunID, &f.OwnedPRID,
		&f.IssueNumber, &f.IssueURL, &f.IssueNote, &f.IssueSeenComment, &f.CheckedAt, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &f, nil
}

func collectFollowUps(rows pgx.Rows, err error) ([]*FollowUp, error) {
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*FollowUp, error) { return scanFollowUp(row) })
}

// GetFollowUp returns one follow-up.
func (s *Store) GetFollowUp(ctx context.Context, id string) (*FollowUp, error) {
	return scanFollowUp(s.pool.QueryRow(ctx, `SELECT `+followUpCols+followUpFrom+`WHERE f.id=$1`, id))
}

// InsertFollowUp records what the reviewer was asked to do once a pull
// request is merged. It starts out waiting, due to be looked at at once.
func (s *Store) InsertFollowUp(ctx context.Context, f *FollowUp) (*FollowUp, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO follow_ups (org_id, repository_id, pr_number, pr_title, pr_url, asked_by, task, thread_comment_id,
			conversation, asked_run_id, unmerged, backport_to)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
		f.OrgID, f.RepositoryID, f.PRNumber, f.PRTitle, f.PRURL, f.AskedBy, f.Task, f.ThreadCommentID, f.Conversation,
		f.AskedRunID, f.Unmerged, f.BackportTo).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetFollowUp(ctx, id)
}

// ListFollowUps lists an org's follow-ups that are not over: waiting for a
// merge, being worked on, or failed, newest first. Done and dropped ones
// are history; a done one shows as the pull request it opened.
func (s *Store) ListFollowUps(ctx context.Context, orgID string) ([]*FollowUp, error) {
	return collectFollowUps(s.pool.Query(ctx, `SELECT `+followUpCols+followUpFrom+
		`WHERE f.org_id=$1 AND f.state IN ('waiting','working','failed') ORDER BY f.created_at DESC`, orgID))
}

// FollowUpByRun finds the follow-up a run is doing, if the run is one that
// does a follow-up.
func (s *Store) FollowUpByRun(ctx context.Context, runID string) (*FollowUp, error) {
	return scanFollowUp(s.pool.QueryRow(ctx, `SELECT `+followUpCols+followUpFrom+`WHERE f.run_id=$1`, runID))
}

// FollowUpByAskedRun finds the follow-up that a follow-up run recorded, in
// whatever state it is by now, if it recorded one.
func (s *Store) FollowUpByAskedRun(ctx context.Context, runID string) (*FollowUp, error) {
	return scanFollowUp(s.pool.QueryRow(ctx, `SELECT `+followUpCols+followUpFrom+`WHERE f.asked_run_id=$1 ORDER BY f.created_at DESC LIMIT 1`, runID))
}

// SetFollowUpTask replaces what a follow-up is to do, as when the harness
// writes the request down in its own words after the server recorded the
// person's.
func (s *Store) SetFollowUpTask(ctx context.Context, id, task string) error {
	return s.updateFollowUp(ctx, id, `task=$2`, task)
}

// ClaimFollowUps returns the follow-ups that are due to be looked at, and
// marks them looked at now, which keeps several servers from taking the same
// one. A waiting one is due when it has never been looked at, when a webhook
// made it due (see FollowUpsDue), or after every. One being worked on is due
// only when no run is doing it any more, which means that run ended badly.
func (s *Store) ClaimFollowUps(ctx context.Context, every time.Duration, limit int) ([]*FollowUp, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE follow_ups SET checked_at=now() WHERE id IN (
			SELECT f.id FROM follow_ups f
			WHERE (f.state='waiting' AND (f.checked_at IS NULL OR f.checked_at < now() - $1::interval))
			   OR (f.state='working' AND f.checked_at < now() - $1::interval AND NOT EXISTS (
					SELECT 1 FROM runs u WHERE u.id=f.run_id AND u.status IN ('queued','running')))
			ORDER BY f.checked_at NULLS FIRST LIMIT $2
			FOR UPDATE SKIP LOCKED)
		RETURNING id`, every, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make([]*FollowUp, 0, len(ids))
	for _, id := range ids {
		f, err := s.GetFollowUp(ctx, id)
		if err == ErrNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// FollowUpsDue makes the waiting follow-ups of a pull request due to be
// looked at now, as when a webhook says the pull request was closed. It
// reports whether there were any.
func (s *Store) FollowUpsDue(ctx context.Context, repositoryID string, prNumber int32) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE follow_ups SET checked_at=NULL
		WHERE repository_id=$1 AND pr_number=$2 AND state='waiting'`, repositoryID, prNumber)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *Store) updateFollowUp(ctx context.Context, id, set string, args ...any) error {
	_, err := s.pool.Exec(ctx, `UPDATE follow_ups SET updated_at=now(), `+set+` WHERE id=$1`, append([]any{id}, args...)...)
	return mapErr(err)
}

// StartFollowUp records that a run is doing a waiting follow-up. It reports
// whether the follow-up was still waiting: one dropped meanwhile is not
// started, and the run is the caller's to cancel.
func (s *Store) StartFollowUp(ctx context.Context, id, runID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE follow_ups SET updated_at=now(), state='working', state_detail='', run_id=$2
		WHERE id=$1 AND state='waiting'`, id, runID)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() > 0, nil
}

// MoveFollowUp moves a follow-up from one state to another, with the
// reason, and reports whether it was in the state it was expected in. The
// watcher acts on what it read a moment ago; a person may have acted since.
func (s *Store) MoveFollowUp(ctx context.Context, id, from, to, detail string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE follow_ups SET updated_at=now(), state=$3, state_detail=$4
		WHERE id=$1 AND state=$2`, id, from, to, detail)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() > 0, nil
}

// FinishFollowUpRun records how the run doing a follow-up ended: done, with
// the pull request it opened if any, or failed. It reports whether runID was
// doing one; most runs are not, and nothing happens for them.
func (s *Store) FinishFollowUpRun(ctx context.Context, runID, state, detail string, ownedPRID *string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE follow_ups SET updated_at=now(), state=$2, state_detail=$3,
		owned_pr_id=coalesce($4, owned_pr_id) WHERE run_id=$1 AND state='working'`, runID, state, detail, ownedPRID)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() > 0, nil
}

// RelinkFollowUpRun hands what a run was to the run that replaces it, as
// when a failed run is retried: the follow-up it was doing is put back to
// work under the new run, and the follow-up it recorded by asking is now
// the new run's, so the rerun's answer refines that one instead of
// recording a second.
func (s *Store) RelinkFollowUpRun(ctx context.Context, oldRunID, newRunID string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE follow_ups SET updated_at=now(), run_id=$2, state='working', state_detail=''
		WHERE run_id=$1 AND state IN ('working','failed')`, oldRunID, newRunID); err != nil {
		return mapErr(err)
	}
	_, err := s.pool.Exec(ctx, `UPDATE follow_ups SET asked_run_id=$2 WHERE asked_run_id=$1`, oldRunID, newRunID)
	return mapErr(err)
}

// DropFollowUp is a person telling the reviewer not to do a follow-up,
// confined to their org. It yields ErrNotFound for one that is over.
func (s *Store) DropFollowUp(ctx context.Context, orgID, id, detail string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE follow_ups SET state='dropped', state_detail=$3, updated_at=now()
		WHERE org_id=$1 AND id=$2 AND state IN ('waiting','working','failed')`, orgID, id, detail)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// IssueOpening is the IssueNote of a follow-up whose issue is being opened.
const IssueOpening = "opening"

// IssueClaimExpiry is how long a claim to open a follow-up's issue holds. A
// claim older than that belongs to a server that died while opening it.
const IssueClaimExpiry = 10 * time.Minute

// ClaimFollowUpIssue marks a follow-up as having its issue opened, and
// reports whether it was this caller's to open: one that has an issue, or
// that was given up on (IssueNote), or that another caller claimed within
// IssueClaimExpiry, is not.
func (s *Store) ClaimFollowUpIssue(ctx context.Context, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE follow_ups SET issue_note=$2, issue_claimed_at=now()
		WHERE id=$1 AND issue_number=0
		  AND (issue_note='' OR (issue_note=$2 AND issue_claimed_at < now() - $3::interval))`, id, IssueOpening, IssueClaimExpiry)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() > 0, nil
}

// SetFollowUpIssue records the issue opened for a follow-up, or, with number
// 0, why none was: note. An empty note with number 0 lets it be tried again.
func (s *Store) SetFollowUpIssue(ctx context.Context, id string, number int32, url, note string) error {
	return s.updateFollowUp(ctx, id, `issue_number=$2, issue_url=$3, issue_note=$4`, number, url, note)
}

// FollowUpByOwnedPR finds the follow-up whose run opened a pull request of
// the reviewer's own, if one did.
func (s *Store) FollowUpByOwnedPR(ctx context.Context, ownedPRID string) (*FollowUp, error) {
	return scanFollowUp(s.pool.QueryRow(ctx, `SELECT `+followUpCols+followUpFrom+`WHERE f.owned_pr_id=$1 ORDER BY f.created_at DESC LIMIT 1`, ownedPRID))
}

// SetFollowUpIssueSeen records the last comment on a follow-up's issue that
// was read, and the task as it stands after it.
func (s *Store) SetFollowUpIssueSeen(ctx context.Context, id string, commentID int64, task string) error {
	return s.updateFollowUp(ctx, id, `issue_seen_comment=$2, task=$3`, commentID, task)
}

// ActiveBackport finds the backport of a pull request to a branch that is
// waiting for the merge or being worked on, if there is one: a second
// request for the same backport is answered with that one.
func (s *Store) ActiveBackport(ctx context.Context, repositoryID string, prNumber int32, branch string) (*FollowUp, error) {
	return scanFollowUp(s.pool.QueryRow(ctx, `SELECT `+followUpCols+followUpFrom+
		`WHERE f.repository_id=$1 AND f.pr_number=$2 AND f.backport_to=$3 AND f.state IN ('waiting','working')
		ORDER BY f.created_at DESC LIMIT 1`, repositoryID, prNumber, branch))
}
