package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// onlineWindow is how recently a connected runner must have been seen to count
// as online. It covers a server replica dying without marking its runners
// disconnected.
const onlineWindow = 45 * time.Second

// Runner is a registered or pending runner. All queries are scoped to an org.
type Runner struct {
	ID          string
	OrgID       string
	Name        string
	Labels      []string
	MaxParallel int32
	// DeepDive lets the reviewer run commands in the checkout, sandboxed.
	DeepDive bool
	// ModelCredentialID is the credential this runner's reviews run on, unless
	// a rule names another. Nil means the organization's default.
	ModelCredentialID     *string
	Registered            bool
	RegistrationExpiresAt *time.Time
	Hostname              string
	Harnesses             []string
	Version               string
	Connected             bool
	LastSeenAt            *time.Time
	CreatedAt             time.Time
}

// Online reports whether the runner currently holds a live tunnel.
func (r *Runner) Online() bool {
	return r.Registered && r.Connected && r.LastSeenAt != nil && time.Since(*r.LastSeenAt) < onlineWindow
}

const runnerCols = `id, org_id, name, labels, max_parallel, credential_hash IS NOT NULL,
	registration_expires_at, hostname, harnesses, version, connected, last_seen_at, created_at, deep_dive, model_credential_id`

func scanRunner(row pgx.Row) (*Runner, error) {
	var r Runner
	if err := row.Scan(&r.ID, &r.OrgID, &r.Name, &r.Labels, &r.MaxParallel, &r.Registered,
		&r.RegistrationExpiresAt, &r.Hostname, &r.Harnesses, &r.Version, &r.Connected, &r.LastSeenAt, &r.CreatedAt, &r.DeepDive, &r.ModelCredentialID); err != nil {
		return nil, mapErr(err)
	}
	return &r, nil
}

// ListRunners lists an org's runners by name.
func (s *Store) ListRunners(ctx context.Context, orgID string) ([]*Runner, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+runnerCols+` FROM runners WHERE org_id=$1 ORDER BY name`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Runner, error) { return scanRunner(row) })
}

// ActiveRunCounts is how many runs are in progress on each of an org's
// runners, by runner ID; runners with none are absent.
func (s *Store) ActiveRunCounts(ctx context.Context, orgID string) (map[string]int32, error) {
	rows, err := s.pool.Query(ctx, `SELECT runner_id, count(*) FROM runs
		WHERE org_id=$1 AND status='running' AND runner_id IS NOT NULL GROUP BY runner_id`, orgID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	counts := map[string]int32{}
	for rows.Next() {
		var id string
		var n int32
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		counts[id] = n
	}
	return counts, rows.Err()
}

// GetRunner returns one runner of an org.
func (s *Store) GetRunner(ctx context.Context, orgID, id string) (*Runner, error) {
	return scanRunner(s.pool.QueryRow(ctx, `SELECT `+runnerCols+` FROM runners WHERE org_id=$1 AND id=$2`, orgID, id))
}

// CreateRunner creates a pending runner and returns its registration token.
func (s *Store) CreateRunner(ctx context.Context, orgID, name string, labels []string, maxParallel int32, deepDive bool, modelCredentialID *string, tokenTTL time.Duration) (*Runner, string, error) {
	token := NewToken("rgr_")
	if labels == nil {
		labels = []string{}
	}
	r, err := scanRunner(s.pool.QueryRow(ctx,
		`INSERT INTO runners (org_id, name, labels, max_parallel, registration_token_hash, registration_expires_at, deep_dive, model_credential_id)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+runnerCols,
		orgID, name, labels, maxParallel, HashToken(token), time.Now().Add(tokenTTL), deepDive, modelCredentialID))
	return r, token, err
}

// UpdateRunner replaces a runner's name, labels, parallelism, deep dive and
// model credential. A
// name taken by another runner of the org yields ErrConflict.
func (s *Store) UpdateRunner(ctx context.Context, orgID, id, name string, labels []string, maxParallel int32, deepDive bool, modelCredentialID *string) (*Runner, error) {
	if labels == nil {
		labels = []string{}
	}
	return scanRunner(s.pool.QueryRow(ctx,
		`UPDATE runners SET name=$3, labels=$4, max_parallel=$5, deep_dive=$6, model_credential_id=$7
		 WHERE org_id=$1 AND id=$2 RETURNING `+runnerCols,
		orgID, id, name, labels, maxParallel, deepDive, modelCredentialID))
}

// RegenerateRunnerToken replaces the registration token of a runner that has
// not registered yet. A registered runner yields ErrConflict.
func (s *Store) RegenerateRunnerToken(ctx context.Context, orgID, id string, tokenTTL time.Duration) (*Runner, string, error) {
	token := NewToken("rgr_")
	r, err := scanRunner(s.pool.QueryRow(ctx,
		`UPDATE runners SET registration_token_hash=$3, registration_expires_at=$4
		 WHERE org_id=$1 AND id=$2 AND credential_hash IS NULL RETURNING `+runnerCols,
		orgID, id, HashToken(token), time.Now().Add(tokenTTL)))
	if err == ErrNotFound {
		if _, getErr := s.GetRunner(ctx, orgID, id); getErr == nil {
			return nil, "", ErrConflict
		}
	}
	return r, token, err
}

// DeleteRunner deletes a runner, which also invalidates its credential.
func (s *Store) DeleteRunner(ctx context.Context, orgID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM runners WHERE org_id=$1 AND id=$2`, orgID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RegisterRunner spends a registration token and returns the new credential
// with the runner and its org slug. The token cannot be used again.
func (s *Store) RegisterRunner(ctx context.Context, registrationToken, hostname, version string) (r *Runner, orgSlug, credential string, err error) {
	credential = NewToken("rgc_")
	r, err = scanRunner(s.pool.QueryRow(ctx,
		`UPDATE runners SET credential_hash=$2, registered_at=now(), registration_token_hash=NULL,
		        registration_expires_at=NULL, hostname=$3, version=$4
		 WHERE registration_token_hash=$1 AND registration_expires_at > now() AND credential_hash IS NULL
		 RETURNING `+runnerCols,
		HashToken(registrationToken), HashToken(credential), hostname, version))
	if err != nil {
		return nil, "", "", err
	}
	if err := s.pool.QueryRow(ctx, `SELECT slug FROM orgs WHERE id=$1`, r.OrgID).Scan(&orgSlug); err != nil {
		return nil, "", "", mapErr(err)
	}
	return r, orgSlug, credential, nil
}

// RunnerByCredential authenticates a runner opening a tunnel.
func (s *Store) RunnerByCredential(ctx context.Context, credential string) (*Runner, error) {
	return scanRunner(s.pool.QueryRow(ctx, `SELECT `+runnerCols+` FROM runners WHERE credential_hash=$1`, HashToken(credential)))
}

// RunnerSeen records what a connected runner reported about itself. It returns
// ErrNotFound if the runner has been deleted, which tells the caller to drop
// the tunnel.
func (s *Store) RunnerSeen(ctx context.Context, id, hostname, version string, harnesses []string) error {
	if harnesses == nil {
		harnesses = []string{}
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE runners SET connected=true, last_seen_at=now(), hostname=$2, version=$3, harnesses=$4 WHERE id=$1`,
		id, hostname, version, harnesses)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RunnerDisconnected marks a runner offline.
func (s *Store) RunnerDisconnected(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE runners SET connected=false WHERE id=$1`, id)
	return mapErr(err)
}
