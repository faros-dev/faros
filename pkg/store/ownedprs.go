package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// States of a pull request the reviewer opened.
const (
	OwnedOpen   = "open"
	OwnedMerged = "merged"
	OwnedClosed = "closed"
	// OwnedReleased is a person telling the reviewer to stop looking after
	// the pull request, which stays open at the provider.
	OwnedReleased = "released"
)

// Phases of an open pull request the reviewer opened.
const (
	// PhaseWorking: a run is writing the next commit.
	PhaseWorking = "working"
	// PhaseChecking: pushed; waiting for the checks and the review of the
	// head commit.
	PhaseChecking = "checking"
	// PhaseReady: the checks pass and the review found nothing to fix.
	PhaseReady = "ready"
	// PhaseStopped: the reviewer gave up; PhaseDetail says why. A person
	// saying something on the pull request starts it again.
	PhaseStopped = "stopped"
)

// OwnedPullRequest is a pull request the reviewer opened because someone
// asked it to, and looks after until it is merged or closed.
type OwnedPullRequest struct {
	ID           string
	OrgID        string
	RepositoryID string
	Repository   string // owner/name
	Number       int32
	Title        string
	URL          string
	// Branch is what the reviewer pushes to, BaseRef what it is merged into.
	Branch  string
	BaseRef string
	// HeadRepository is the "owner/name" of the fork Branch is in, when the
	// reviewer's account may not push to the repository itself. Empty when
	// the branch is in the repository.
	HeadRepository string
	HeadSHA        string
	// SourcePRNumber is the pull request it was asked for on, RequestedBy
	// who asked, as "@login".
	SourcePRNumber int32
	RequestedBy    string
	State          string
	Phase          string
	PhaseDetail    string
	// Attempts counts the iterations made without a person asking, since
	// one last did. At MaxAttempts the reviewer gives up.
	Attempts    int32
	MaxAttempts int32
	// FeedbackAt is when a person last said something on the pull request
	// that no iteration has taken up; nil when there is nothing. Comments
	// written after FeedbackSince are the ones still to be read.
	FeedbackAt    *time.Time
	FeedbackSince time.Time
	PushedAt      time.Time
	LastRunID     *string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// PushRepository is the "owner/name" of the repository Branch is in.
func (o *OwnedPullRequest) PushRepository() string {
	if o.HeadRepository != "" {
		return o.HeadRepository
	}
	return o.Repository
}

const ownedCols = `o.id, o.org_id, o.repository_id, p.full_name, o.number, o.title, o.url, o.branch, o.base_ref,
	o.head_sha, o.source_pr_number, o.requested_by, o.state, o.phase, o.phase_detail, o.attempts, o.max_attempts,
	o.feedback_at, o.feedback_since, o.pushed_at, o.last_run_id, o.created_at, o.updated_at, o.head_repository`

const ownedFrom = ` FROM owned_pull_requests o JOIN repositories p ON p.id=o.repository_id `

func scanOwned(row pgx.Row) (*OwnedPullRequest, error) {
	var o OwnedPullRequest
	if err := row.Scan(&o.ID, &o.OrgID, &o.RepositoryID, &o.Repository, &o.Number, &o.Title, &o.URL, &o.Branch,
		&o.BaseRef, &o.HeadSHA, &o.SourcePRNumber, &o.RequestedBy, &o.State, &o.Phase, &o.PhaseDetail, &o.Attempts,
		&o.MaxAttempts, &o.FeedbackAt, &o.FeedbackSince, &o.PushedAt, &o.LastRunID, &o.CreatedAt, &o.UpdatedAt,
		&o.HeadRepository); err != nil {
		return nil, mapErr(err)
	}
	return &o, nil
}

func collectOwned(rows pgx.Rows, err error) ([]*OwnedPullRequest, error) {
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*OwnedPullRequest, error) { return scanOwned(row) })
}

// GetOwnedPullRequest returns one pull request the reviewer opened.
func (s *Store) GetOwnedPullRequest(ctx context.Context, id string) (*OwnedPullRequest, error) {
	return scanOwned(s.pool.QueryRow(ctx, `SELECT `+ownedCols+ownedFrom+`WHERE o.id=$1`, id))
}

// InsertOwnedPullRequest records a pull request the reviewer just opened. It
// starts out waiting for its checks.
func (s *Store) InsertOwnedPullRequest(ctx context.Context, o *OwnedPullRequest) (*OwnedPullRequest, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO owned_pull_requests (org_id, repository_id, number, title, url, branch, base_ref, head_sha,
			source_pr_number, requested_by, last_run_id, head_repository)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
		o.OrgID, o.RepositoryID, o.Number, o.Title, o.URL, o.Branch, o.BaseRef, o.HeadSHA, o.SourcePRNumber,
		o.RequestedBy, o.LastRunID, o.HeadRepository).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetOwnedPullRequest(ctx, id)
}

// OwnedPullRequestByNumber finds the pull request with a number among those
// the reviewer opened in a repository and still looks after.
func (s *Store) OwnedPullRequestByNumber(ctx context.Context, repositoryID string, number int32) (*OwnedPullRequest, error) {
	return scanOwned(s.pool.QueryRow(ctx, `SELECT `+ownedCols+ownedFrom+
		`WHERE o.repository_id=$1 AND o.number=$2 AND o.state='open'`, repositoryID, number))
}

// ListOwnedPullRequests lists the pull requests an org's reviewer opened and
// still looks after, newest first.
func (s *Store) ListOwnedPullRequests(ctx context.Context, orgID string) ([]*OwnedPullRequest, error) {
	return collectOwned(s.pool.Query(ctx, `SELECT `+ownedCols+ownedFrom+
		`WHERE o.org_id=$1 AND o.state='open' ORDER BY o.created_at DESC`, orgID))
}

// ClaimOwnedPullRequests returns the open pull requests whose state at the
// provider is due to be looked at, and marks them looked at now, which keeps
// several servers from taking the same one.
//
// One that waits for its checks, or that a person has said something on, is
// due every active; one that is ready or stopped only changes when a person
// acts, and is due every idle. One that is being worked on is due only when
// no run is working on it any more, which means that run ended badly.
func (s *Store) ClaimOwnedPullRequests(ctx context.Context, active, idle time.Duration, limit int) ([]*OwnedPullRequest, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE owned_pull_requests SET checked_at=now() WHERE id IN (
			SELECT o.id FROM owned_pull_requests o
			WHERE o.state='open' AND (
				o.checked_at IS NULL
				OR (o.phase='working' AND o.checked_at < now() - $1::interval AND NOT EXISTS (
					SELECT 1 FROM runs u WHERE u.owned_pr_id=o.id AND u.status IN ('queued','running')))
				OR (o.phase <> 'working' AND (o.phase='checking' OR o.feedback_at IS NOT NULL) AND o.checked_at < now() - $1::interval)
				OR (o.phase <> 'working' AND o.checked_at < now() - $2::interval))
			ORDER BY o.checked_at NULLS FIRST LIMIT $3
			FOR UPDATE SKIP LOCKED)
		RETURNING id`, active, idle, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make([]*OwnedPullRequest, 0, len(ids))
	for _, id := range ids {
		o, err := s.GetOwnedPullRequest(ctx, id)
		if err == ErrNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

func (s *Store) updateOwned(ctx context.Context, id, set string, args ...any) error {
	_, err := s.pool.Exec(ctx, `UPDATE owned_pull_requests SET updated_at=now(), `+set+` WHERE id=$1`, append([]any{id}, args...)...)
	return mapErr(err)
}

// NoteOwnedFeedback records that a person said something on the pull request
// that an iteration should take up, and makes it due to be looked at.
func (s *Store) NoteOwnedFeedback(ctx context.Context, id string) error {
	return s.updateOwned(ctx, id, `feedback_at=now(), checked_at=NULL`)
}

// SetOwnedPhase moves a pull request to a phase, with the reason.
func (s *Store) SetOwnedPhase(ctx context.Context, id, phase, detail string) error {
	return s.updateOwned(ctx, id, `phase=$2, phase_detail=$3`, phase, detail)
}

// SetOwnedState records that a pull request was merged, closed or released,
// after which the reviewer no longer looks after it.
func (s *Store) SetOwnedState(ctx context.Context, id, state string) error {
	return s.updateOwned(ctx, id, `state=$2`, state)
}

// ReleaseOwnedPullRequest is SetOwnedState for a person's request, confined
// to their org. It yields ErrNotFound for a pull request that is not open.
func (s *Store) ReleaseOwnedPullRequest(ctx context.Context, orgID, id string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE owned_pull_requests SET state='released', updated_at=now()
		WHERE org_id=$1 AND id=$2 AND state='open'`, orgID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// OwnedIterationStarted records that a run is working on the pull request.
// With feedback, the run takes up what people said until readUntil: the
// attempts start over, since a person asked for this one.
func (s *Store) OwnedIterationStarted(ctx context.Context, id, runID string, feedback bool, readUntil time.Time) error {
	if feedback {
		return s.updateOwned(ctx, id, `phase='working', phase_detail='', last_run_id=$2, attempts=0,
			feedback_at = CASE WHEN feedback_at > $3 THEN feedback_at ELSE NULL END, feedback_since=$3`, runID, readUntil)
	}
	return s.updateOwned(ctx, id, `phase='working', phase_detail='', last_run_id=$2, attempts=attempts+1`, runID)
}

// SetOwnedHead records a new head commit, the reviewer's own or someone
// else's, and goes back to waiting for its checks.
func (s *Store) SetOwnedHead(ctx context.Context, id, headSHA string) error {
	return s.updateOwned(ctx, id, `head_sha=$2, pushed_at=now(), phase='checking', phase_detail='', checked_at=NULL`, headSHA)
}

// SetOwnedTitle keeps the title in step with the provider's.
func (s *Store) SetOwnedTitle(ctx context.Context, id, title string) error {
	return s.updateOwned(ctx, id, `title=$2`, title)
}

// ClearOwnedFeedback records that what people said until readUntil needed
// no iteration.
func (s *Store) ClearOwnedFeedback(ctx context.Context, id string, readUntil time.Time) error {
	return s.updateOwned(ctx, id, `feedback_at = CASE WHEN feedback_at > $2 THEN feedback_at ELSE NULL END, feedback_since=$2`, readUntil)
}
