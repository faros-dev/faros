package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// Item kinds and states, as stored.
const (
	ItemIssue = "issue"
	ItemPull  = "pull"

	ItemOpen   = "open"
	ItemClosed = "closed"
	ItemMerged = "merged"
)

// ItemLabel is a label on an issue or pull request.
type ItemLabel struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// ItemReview is the latest review one person left on a pull request.
type ItemReview struct {
	Login       string    `json:"login"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// Item is an issue or pull request of a tracked repository, as last read from
// the code provider. The fields after MergedAt are for pull requests only.
type Item struct {
	ID             string
	OrgID          string
	RepositoryID   string
	RepositoryName string
	Kind           string
	Number         int
	Title          string
	HTMLURL        string
	State          string
	StateReason    string
	Draft          bool
	Author         string
	Assignees      []string
	Labels         []ItemLabel
	Milestone      string
	Comments       int
	CreatedAt      time.Time
	UpdatedAt      time.Time
	ClosedAt       *time.Time
	MergedAt       *time.Time

	RequestedReviewers []string
	RequestedTeams     []string
	Reviews            []ItemReview
	ReviewDecision     string
	ReviewState        string
	Checks             string
	Mergeable          string
	Additions          int
	Deletions          int
	HeadRef            string
	BaseRef            string
}

// HasLabel reports whether the item carries a label, by exact name.
func (it *Item) HasLabel(name string) bool {
	for _, l := range it.Labels {
		if l.Name == name {
			return true
		}
	}
	return false
}

// UpsertItems stores what was read about items of one repository. Nothing
// is stored once the repository is no longer tracked: a sync that was
// running when tracking was turned off must not bring back what that removed.
//
// The check locks the repository's row (FOR SHARE) for the batch. While
// tracking is being turned off, the batch waits for that to commit and then
// sees it off; once the batch holds the lock, turning tracking off waits for
// the batch, and its DELETE then removes what the batch stored.
func (s *Store) UpsertItems(ctx context.Context, orgID, repositoryID string, items []*Item) error {
	if len(items) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, it := range items {
		labels, err := json.Marshal(it.Labels)
		if err != nil {
			return err
		}
		if it.Labels == nil {
			labels = []byte("[]")
		}
		reviews, err := json.Marshal(it.Reviews)
		if err != nil {
			return err
		}
		if it.Reviews == nil {
			reviews = []byte("[]")
		}
		batch.Queue(`
			INSERT INTO repository_items (org_id, repository_id, kind, number, title, html_url, state, state_reason,
				draft, author, assignees, labels, milestone, comments, created_at, updated_at, closed_at, merged_at,
				requested_reviewers, requested_teams, reviews, review_decision, review_state, checks, mergeable,
				additions, deletions, head_ref, base_ref, synced_at)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,now()
			WHERE EXISTS (SELECT 1 FROM repositories WHERE id=$2 AND items_tracked FOR SHARE)
			ON CONFLICT (repository_id, kind, number) DO UPDATE SET
				title=EXCLUDED.title, html_url=EXCLUDED.html_url, state=EXCLUDED.state, state_reason=EXCLUDED.state_reason,
				draft=EXCLUDED.draft, author=EXCLUDED.author, assignees=EXCLUDED.assignees, labels=EXCLUDED.labels,
				milestone=EXCLUDED.milestone, comments=EXCLUDED.comments, created_at=EXCLUDED.created_at,
				updated_at=EXCLUDED.updated_at, closed_at=EXCLUDED.closed_at, merged_at=EXCLUDED.merged_at,
				requested_reviewers=EXCLUDED.requested_reviewers, requested_teams=EXCLUDED.requested_teams,
				reviews=EXCLUDED.reviews, review_decision=EXCLUDED.review_decision, review_state=EXCLUDED.review_state,
				checks=EXCLUDED.checks, mergeable=EXCLUDED.mergeable, additions=EXCLUDED.additions,
				deletions=EXCLUDED.deletions, head_ref=EXCLUDED.head_ref, base_ref=EXCLUDED.base_ref, synced_at=now()`,
			orgID, repositoryID, it.Kind, it.Number, it.Title, it.HTMLURL, it.State, it.StateReason,
			it.Draft, it.Author, nonNil(it.Assignees), labels, it.Milestone, it.Comments, it.CreatedAt, it.UpdatedAt,
			it.ClosedAt, it.MergedAt, nonNil(it.RequestedReviewers), nonNil(it.RequestedTeams), reviews,
			it.ReviewDecision, it.ReviewState, it.Checks, it.Mergeable, it.Additions, it.Deletions, it.HeadRef, it.BaseRef)
	}
	return mapErr(s.pool.SendBatch(ctx, batch).Close())
}

// ForgetOpenItemsExcept removes a repository's open items of one kind whose
// numbers are not in keep: ones the provider no longer lists as open without
// having said they closed, because they were deleted or transferred.
func (s *Store) ForgetOpenItemsExcept(ctx context.Context, repositoryID, kind string, keep []int) error {
	if keep == nil {
		// nil goes to the database as NULL, which would keep everything.
		keep = []int{}
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM repository_items
		WHERE repository_id=$1 AND kind=$2 AND state='open' AND NOT (number = ANY($3))`,
		repositoryID, kind, keep)
	return mapErr(err)
}

// ForgetClosedItemsBefore removes a repository's items that closed before a time.
func (s *Store) ForgetClosedItemsBefore(ctx context.Context, repositoryID string, before time.Time) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM repository_items
		WHERE repository_id=$1 AND state<>'open' AND coalesce(closed_at, merged_at, updated_at) < $2`,
		repositoryID, before)
	return mapErr(err)
}

const itemCols = `it.id, it.org_id, it.repository_id, r.full_name, it.kind, it.number, it.title, it.html_url, it.state,
	it.state_reason, it.draft, it.author, it.assignees, it.labels, it.milestone, it.comments, it.created_at,
	it.updated_at, it.closed_at, it.merged_at, it.requested_reviewers, it.requested_teams, it.reviews,
	it.review_decision, it.review_state, it.checks, it.mergeable, it.additions, it.deletions, it.head_ref, it.base_ref`

func scanItem(row pgx.Row) (*Item, error) {
	var it Item
	var labels, reviews []byte
	if err := row.Scan(&it.ID, &it.OrgID, &it.RepositoryID, &it.RepositoryName, &it.Kind, &it.Number, &it.Title,
		&it.HTMLURL, &it.State, &it.StateReason, &it.Draft, &it.Author, &it.Assignees, &labels, &it.Milestone,
		&it.Comments, &it.CreatedAt, &it.UpdatedAt, &it.ClosedAt, &it.MergedAt, &it.RequestedReviewers,
		&it.RequestedTeams, &reviews, &it.ReviewDecision, &it.ReviewState, &it.Checks, &it.Mergeable,
		&it.Additions, &it.Deletions, &it.HeadRef, &it.BaseRef); err != nil {
		return nil, mapErr(err)
	}
	if err := json.Unmarshal(labels, &it.Labels); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(reviews, &it.Reviews); err != nil {
		return nil, err
	}
	return &it, nil
}

// ItemQuery narrows ListItems. Filtering beyond this is left to the caller:
// the open items of an organization are few enough to hand over whole.
type ItemQuery struct {
	Kind string
	// States to include; empty means open only.
	States []string
	// RepositoryIDs to include; empty means every tracked repository.
	RepositoryIDs []string
	// Limit bounds the answer; the most recently updated come first.
	Limit int
}

// ListItems lists items of an organization's tracked repositories, most
// recently updated first.
func (s *Store) ListItems(ctx context.Context, orgID string, q ItemQuery) ([]*Item, error) {
	states := q.States
	if len(states) == 0 {
		states = []string{ItemOpen}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 5000
	}
	rows, err := s.pool.Query(ctx, `SELECT `+itemCols+`
		FROM repository_items it JOIN repositories r ON r.id=it.repository_id
		WHERE it.org_id=$1 AND it.kind=$2 AND it.state = ANY($3) AND r.items_tracked
			AND (coalesce(cardinality($4::uuid[]), 0) = 0 OR it.repository_id = ANY($4::uuid[]))
		ORDER BY it.updated_at DESC LIMIT $5`,
		orgID, q.Kind, states, q.RepositoryIDs, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Item, error) { return scanItem(row) })
}

// OpenItemCounts counts the open items of each tracked repository of an org,
// by repository ID and then kind.
func (s *Store) OpenItemCounts(ctx context.Context, orgID string) (map[string]map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT it.repository_id, it.kind, count(*) FROM repository_items it
		JOIN repositories r ON r.id=it.repository_id
		WHERE it.org_id=$1 AND it.state='open' AND r.items_tracked
		GROUP BY it.repository_id, it.kind`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]map[string]int{}
	for rows.Next() {
		var repo, kind string
		var n int
		if err := rows.Scan(&repo, &kind, &n); err != nil {
			return nil, err
		}
		if counts[repo] == nil {
			counts[repo] = map[string]int{}
		}
		counts[repo][kind] = n
	}
	return counts, rows.Err()
}

// SetRepositoryItemsTracked says whether a repository's issues and pull
// requests are copied. Turning it off forgets the copy.
func (s *Store) SetRepositoryItemsTracked(ctx context.Context, orgID, id string, on bool) (*Repository, error) {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE repositories SET items_tracked=$3,
				items_claimed_at = CASE WHEN $3 AND NOT items_tracked THEN NULL ELSE items_claimed_at END,
				items_cursor = CASE WHEN $3 THEN items_cursor ELSE NULL END,
				items_full_at = CASE WHEN $3 THEN items_full_at ELSE NULL END,
				items_synced_at = CASE WHEN $3 THEN items_synced_at ELSE NULL END,
				items_sync_error = CASE WHEN $3 THEN items_sync_error ELSE '' END
			WHERE org_id=$1 AND id=$2`, orgID, id, on)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if !on {
			_, err = tx.Exec(ctx, `DELETE FROM repository_items WHERE repository_id=$1`, id)
		}
		return mapErr(err)
	})
	if err != nil {
		return nil, err
	}
	return s.GetRepository(ctx, orgID, id)
}

// RequestItemSync makes tracked repositories of an org due for a sync now.
// No IDs means all of them.
func (s *Store) RequestItemSync(ctx context.Context, orgID string, ids []string) error {
	_, err := s.pool.Exec(ctx, `UPDATE repositories SET items_claimed_at=NULL
		WHERE org_id=$1 AND items_tracked AND (items_retry_at IS NULL OR items_retry_at < now())
			AND (coalesce(cardinality($2::uuid[]), 0) = 0 OR id = ANY($2::uuid[]))`, orgID, ids)
	return mapErr(err)
}

// ItemSync is a tracked repository that is due to be synced.
type ItemSync struct {
	ID    string
	OrgID string
	// Cursor is the time up to which updates were read; nil before the first sync.
	Cursor *time.Time
	// FullAt is when the open items were last read in full.
	FullAt *time.Time
}

// ClaimRepositoriesToSync returns tracked repositories not synced within
// interval, and marks them taken now so other servers leave them alone.
func (s *Store) ClaimRepositoriesToSync(ctx context.Context, limit int, interval time.Duration) ([]ItemSync, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE repositories SET items_claimed_at=now() WHERE id IN (
			SELECT id FROM repositories
			WHERE items_tracked AND (items_retry_at IS NULL OR items_retry_at < now())
				AND (items_claimed_at IS NULL OR items_claimed_at < now() - make_interval(secs => $2))
			ORDER BY items_claimed_at NULLS FIRST LIMIT $1
			FOR UPDATE SKIP LOCKED)
		RETURNING id, org_id, items_cursor, items_full_at`, limit, interval.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ItemSync, error) {
		var it ItemSync
		err := row.Scan(&it.ID, &it.OrgID, &it.Cursor, &it.FullAt)
		return it, err
	})
}

// ItemSyncResult is the outcome of a sync. A nil Cursor or FullAt leaves the
// stored one as it is.
type ItemSyncResult struct {
	Cursor  *time.Time
	FullAt  *time.Time
	RetryAt *time.Time
	Error   string
}

// SetRepositorySync records the outcome of a sync. A repository that stopped
// being tracked while it ran keeps the cleared state tracking it off left.
func (s *Store) SetRepositorySync(ctx context.Context, id string, r ItemSyncResult) error {
	_, err := s.pool.Exec(ctx, `UPDATE repositories SET items_synced_at=now(),
			items_cursor=coalesce($2, items_cursor), items_full_at=coalesce($3, items_full_at),
			items_retry_at=$4, items_sync_error=$5
		WHERE id=$1 AND items_tracked`, id, r.Cursor, r.FullAt, r.RetryAt, r.Error)
	return mapErr(err)
}

// SavedView is a named filter of the issues or pull requests page.
type SavedView struct {
	ID        string
	OrgID     string
	UserID    string
	Page      string
	Name      string
	Query     string
	Pinned    bool
	CreatedAt time.Time
}

const savedViewCols = `id, org_id, user_id, page, name, query, pinned, created_at`

func scanSavedView(row pgx.Row) (*SavedView, error) {
	var v SavedView
	if err := row.Scan(&v.ID, &v.OrgID, &v.UserID, &v.Page, &v.Name, &v.Query, &v.Pinned, &v.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &v, nil
}

// ListSavedViews lists one person's views in an org, oldest first.
func (s *Store) ListSavedViews(ctx context.Context, orgID, userID string) ([]*SavedView, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+savedViewCols+` FROM saved_views
		WHERE org_id=$1 AND user_id=$2 ORDER BY created_at, id`, orgID, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*SavedView, error) { return scanSavedView(row) })
}

// CreateSavedView stores a new view.
func (s *Store) CreateSavedView(ctx context.Context, v *SavedView) (*SavedView, error) {
	return scanSavedView(s.pool.QueryRow(ctx, `INSERT INTO saved_views (org_id, user_id, page, name, query, pinned)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING `+savedViewCols, v.OrgID, v.UserID, v.Page, v.Name, v.Query, v.Pinned))
}

// UpdateSavedView changes one person's view. Nil fields are left as they are.
func (s *Store) UpdateSavedView(ctx context.Context, orgID, userID, id string, name, query *string, pinned *bool) (*SavedView, error) {
	return scanSavedView(s.pool.QueryRow(ctx, `UPDATE saved_views SET
			name=coalesce($4, name), query=coalesce($5, query), pinned=coalesce($6, pinned)
		WHERE org_id=$1 AND user_id=$2 AND id=$3 RETURNING `+savedViewCols, orgID, userID, id, name, query, pinned))
}

// DeleteSavedView removes one person's view.
func (s *Store) DeleteSavedView(ctx context.Context, orgID, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM saved_views WHERE org_id=$1 AND user_id=$2 AND id=$3`, orgID, userID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
