package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Role is a member's role in an org.
type Role string

// Roles, from least to most privileged.
const (
	RoleMember Role = "member"
	RoleAdmin  Role = "admin"
	RoleOwner  Role = "owner"
)

// AtLeast reports whether r grants everything min does.
func (r Role) AtLeast(min Role) bool {
	rank := map[Role]int{RoleMember: 1, RoleAdmin: 2, RoleOwner: 3}
	return rank[r] >= rank[min] && rank[r] > 0
}

// ErrLastOwner is returned when a change would leave an org without an owner.
var ErrLastOwner = errors.New("an organization must keep at least one owner")

// Org is a tenant. Role is the calling user's role in it.
type Org struct {
	ID                string
	Slug              string
	Name              string
	Personal          bool
	MaxConcurrentRuns int32
	// QueueTimeout is how long a review may wait for a runner.
	QueueTimeoutSeconds int32
	// TrustedForkAuthors are the GitHub accounts whose pull requests from
	// forks are reviewed automatically, like those from the repository itself.
	TrustedForkAuthors []TrustedForkAuthor
	CreatedAt          time.Time
	Role               Role
}

// TrustedForkAuthor is a GitHub account an org trusts. ID is what is matched;
// Login is how the account was named when it was added.
type TrustedForkAuthor struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
}

func trustedForkAuthorsJSON(authors []TrustedForkAuthor) ([]byte, error) {
	if authors == nil {
		authors = []TrustedForkAuthor{}
	}
	return json.Marshal(authors)
}

const orgCols = `o.id, o.slug, o.name, o.personal, o.max_concurrent_runs, o.queue_timeout_seconds, o.trusted_fork_authors, o.created_at, m.role`

func scanOrg(row pgx.Row) (*Org, error) {
	var o Org
	var authors []byte
	if err := row.Scan(&o.ID, &o.Slug, &o.Name, &o.Personal, &o.MaxConcurrentRuns, &o.QueueTimeoutSeconds, &authors, &o.CreatedAt, &o.Role); err != nil {
		return nil, mapErr(err)
	}
	if len(authors) > 0 {
		if err := json.Unmarshal(authors, &o.TrustedForkAuthors); err != nil {
			return nil, err
		}
	}
	return &o, nil
}

// ListOrgs lists the orgs a user belongs to, personal org first.
func (s *Store) ListOrgs(ctx context.Context, userID string) ([]*Org, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+orgCols+` FROM orgs o JOIN memberships m ON m.org_id=o.id
		 WHERE m.user_id=$1 ORDER BY o.personal DESC, o.slug`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Org, error) { return scanOrg(row) })
}

// OrgForUser returns an org by slug if the user is a member. A non-member gets
// ErrNotFound, so org existence does not leak across tenants.
func (s *Store) OrgForUser(ctx context.Context, slug, userID string) (*Org, error) {
	return scanOrg(s.pool.QueryRow(ctx,
		`SELECT `+orgCols+` FROM orgs o JOIN memberships m ON m.org_id=o.id
		 WHERE o.slug=$1 AND m.user_id=$2`, slug, userID))
}

// CreateOrg creates an org owned by the given user.
func (s *Store) CreateOrg(ctx context.Context, slug, name, ownerID string) (*Org, error) {
	var org *Org
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO orgs (slug, name) VALUES ($1,$2) RETURNING id`, slug, name).Scan(&id); err != nil {
			return mapErr(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1,$2,'owner')`, id, ownerID); err != nil {
			return err
		}
		var err error
		org, err = scanOrg(tx.QueryRow(ctx,
			`SELECT `+orgCols+` FROM orgs o JOIN memberships m ON m.org_id=o.id WHERE o.id=$1 AND m.user_id=$2`, id, ownerID))
		return err
	})
	return org, err
}

// UpdateOrg changes an org's settings and returns it as seen by userID.
func (s *Store) UpdateOrg(ctx context.Context, orgID, userID, name string, maxConcurrentRuns, queueTimeoutSeconds int32, trustedForkAuthors []TrustedForkAuthor) (*Org, error) {
	authors, err := trustedForkAuthorsJSON(trustedForkAuthors)
	if err != nil {
		return nil, err
	}
	if _, err := s.pool.Exec(ctx, `UPDATE orgs SET name=$2, max_concurrent_runs=$3, queue_timeout_seconds=$4, trusted_fork_authors=$5 WHERE id=$1`,
		orgID, name, maxConcurrentRuns, queueTimeoutSeconds, authors); err != nil {
		return nil, mapErr(err)
	}
	return scanOrg(s.pool.QueryRow(ctx,
		`SELECT `+orgCols+` FROM orgs o JOIN memberships m ON m.org_id=o.id WHERE o.id=$1 AND m.user_id=$2`, orgID, userID))
}

// TrustedForkAuthors returns the accounts whose pull requests from forks an
// org reviews automatically.
func (s *Store) TrustedForkAuthors(ctx context.Context, orgID string) ([]TrustedForkAuthor, error) {
	var raw []byte
	if err := s.pool.QueryRow(ctx, `SELECT trusted_fork_authors FROM orgs WHERE id=$1`, orgID).Scan(&raw); err != nil {
		return nil, mapErr(err)
	}
	var authors []TrustedForkAuthor
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &authors); err != nil {
			return nil, err
		}
	}
	return authors, nil
}

// DeleteOrg removes an org and, by cascade, everything in it. It returns the
// IDs of the runners and of the active runs it had, so the caller can drop
// their tunnels and stop their work. A personal org yields ErrConflict.
func (s *Store) DeleteOrg(ctx context.Context, orgID string) (runnerIDs, activeRunIDs []string, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var personal bool
		if err := tx.QueryRow(ctx, `SELECT personal FROM orgs WHERE id=$1 FOR UPDATE`, orgID).Scan(&personal); err != nil {
			return mapErr(err)
		}
		if personal {
			return ErrConflict
		}
		rows, err := tx.Query(ctx, `SELECT id::text FROM runners WHERE org_id=$1`, orgID)
		if err != nil {
			return err
		}
		if runnerIDs, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id::text FROM runs WHERE org_id=$1 AND status IN ('queued','running')`, orgID)
		if err != nil {
			return err
		}
		if activeRunIDs, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM orgs WHERE id=$1`, orgID)
		return mapErr(err)
	})
	return runnerIDs, activeRunIDs, err
}

// Member is a user's membership of an org.
type Member struct {
	User     User
	Role     Role
	JoinedAt time.Time
}

const memberCols = `u.id, u.login, u.name, u.email, u.avatar_url, u.instance_admin, u.created_at, m.role, m.created_at`

func scanMember(row pgx.Row) (*Member, error) {
	var m Member
	u := &m.User
	if err := row.Scan(&u.ID, &u.Login, &u.Name, &u.Email, &u.AvatarURL, &u.InstanceAdmin, &u.CreatedAt, &m.Role, &m.JoinedAt); err != nil {
		return nil, mapErr(err)
	}
	return &m, nil
}

// ListMembers lists an org's members, owners first.
func (s *Store) ListMembers(ctx context.Context, orgID string) ([]*Member, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+memberCols+` FROM memberships m JOIN users u ON u.id=m.user_id
		 WHERE m.org_id=$1
		 ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, u.login`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Member, error) { return scanMember(row) })
}

func getMember(ctx context.Context, tx pgx.Tx, orgID, userID string) (*Member, error) {
	return scanMember(tx.QueryRow(ctx,
		`SELECT `+memberCols+` FROM memberships m JOIN users u ON u.id=m.user_id
		 WHERE m.org_id=$1 AND m.user_id=$2`, orgID, userID))
}

// AddMember adds an existing user to an org.
func (s *Store) AddMember(ctx context.Context, orgID, userID string, role Role) (*Member, error) {
	var m *Member
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1,$2,$3)`, orgID, userID, role); err != nil {
			return mapErr(err)
		}
		var err error
		m, err = getMember(ctx, tx, orgID, userID)
		return err
	})
	return m, err
}

// lockOwners locks the org's owner rows and returns how many there are, so
// concurrent demotions cannot remove the last owner.
func lockOwners(ctx context.Context, tx pgx.Tx, orgID string) (int, error) {
	rows, err := tx.Query(ctx, `SELECT user_id FROM memberships WHERE org_id=$1 AND role='owner' FOR UPDATE`, orgID)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return len(ids), err
}

// UpdateMemberRole changes a member's role, refusing to demote the last owner.
func (s *Store) UpdateMemberRole(ctx context.Context, orgID, userID string, role Role) (*Member, error) {
	var m *Member
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		owners, err := lockOwners(ctx, tx, orgID)
		if err != nil {
			return err
		}
		current, err := getMember(ctx, tx, orgID, userID)
		if err != nil {
			return err
		}
		if current.Role == RoleOwner && role != RoleOwner && owners <= 1 {
			return ErrLastOwner
		}
		if _, err := tx.Exec(ctx, `UPDATE memberships SET role=$3 WHERE org_id=$1 AND user_id=$2`, orgID, userID, role); err != nil {
			return mapErr(err)
		}
		m, err = getMember(ctx, tx, orgID, userID)
		return err
	})
	return m, err
}

// RemoveMember removes a member, refusing to remove the last owner.
func (s *Store) RemoveMember(ctx context.Context, orgID, userID string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		owners, err := lockOwners(ctx, tx, orgID)
		if err != nil {
			return err
		}
		current, err := getMember(ctx, tx, orgID, userID)
		if err != nil {
			return err
		}
		if current.Role == RoleOwner && owners <= 1 {
			return ErrLastOwner
		}
		_, err = tx.Exec(ctx, `DELETE FROM memberships WHERE org_id=$1 AND user_id=$2`, orgID, userID)
		return err
	})
}
