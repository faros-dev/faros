package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Model credential kinds and auth schemes.
const (
	ModelKindAnthropic = "anthropic"
	AuthAPIKey         = "api_key"
	AuthBearer         = "bearer"
	// AuthOAuthToken is a Claude subscription token from "claude setup-token".
	AuthOAuthToken = "oauth_token"
)

// ModelCredential is a model endpoint and its sealed secret.
type ModelCredential struct {
	ID         string
	OrgID      string
	Name       string
	Kind       string
	BaseURL    string
	AuthScheme string
	Model      string
	// EncSecret is sealed by the caller; this package never sees the secret.
	EncSecret  []byte
	SecretHint string
	IsDefault  bool
	CreatedBy  *string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	LastUsedAt *time.Time
	RuleCount  int32
	// RunnerCount is how many runners name this credential.
	RunnerCount int32
}

const modelCredentialCols = `c.id, c.org_id, c.name, c.kind, c.base_url, c.auth_scheme, c.model, c.enc_secret,
	c.secret_hint, c.is_default, c.created_by, c.created_at, c.updated_at, c.last_used_at,
	(SELECT count(*) FROM rules r WHERE r.model_credential_id=c.id),
	(SELECT count(*) FROM runners n WHERE n.model_credential_id=c.id)`

func scanModelCredential(row pgx.Row) (*ModelCredential, error) {
	var c ModelCredential
	if err := row.Scan(&c.ID, &c.OrgID, &c.Name, &c.Kind, &c.BaseURL, &c.AuthScheme, &c.Model, &c.EncSecret,
		&c.SecretHint, &c.IsDefault, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt, &c.LastUsedAt, &c.RuleCount, &c.RunnerCount); err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

// ListModelCredentials lists an org's credentials, the default first.
func (s *Store) ListModelCredentials(ctx context.Context, orgID string) ([]*ModelCredential, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+modelCredentialCols+` FROM model_credentials c
		WHERE c.org_id=$1 ORDER BY c.is_default DESC, lower(c.name)`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ModelCredential, error) { return scanModelCredential(row) })
}

// GetModelCredential returns one credential of an org.
func (s *Store) GetModelCredential(ctx context.Context, orgID, id string) (*ModelCredential, error) {
	return scanModelCredential(s.pool.QueryRow(ctx, `SELECT `+modelCredentialCols+` FROM model_credentials c
		WHERE c.org_id=$1 AND c.id=$2`, orgID, id))
}

// DefaultModelCredential returns the org's default credential, or
// ErrNotFound when it has none.
func (s *Store) DefaultModelCredential(ctx context.Context, orgID string) (*ModelCredential, error) {
	return scanModelCredential(s.pool.QueryRow(ctx, `SELECT `+modelCredentialCols+` FROM model_credentials c
		WHERE c.org_id=$1 AND c.is_default`, orgID))
}

// clearDefault makes room for a new default.
func clearDefault(ctx context.Context, tx pgx.Tx, orgID, exceptID string) error {
	_, err := tx.Exec(ctx, `UPDATE model_credentials SET is_default=false WHERE org_id=$1 AND is_default AND id<>$2`, orgID, exceptID)
	return mapErr(err)
}

// InsertModelCredential stores a new credential. The ID is set by the caller,
// because the secret is sealed against it before the row exists.
func (s *Store) InsertModelCredential(ctx context.Context, c *ModelCredential) (*ModelCredential, error) {
	var out *ModelCredential
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if c.IsDefault {
			if err := clearDefault(ctx, tx, c.OrgID, c.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO model_credentials (id, org_id, name, kind, base_url, auth_scheme, model, enc_secret, secret_hint, is_default, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			c.ID, c.OrgID, c.Name, c.Kind, c.BaseURL, c.AuthScheme, c.Model, c.EncSecret, c.SecretHint, c.IsDefault, c.CreatedBy); err != nil {
			return mapErr(err)
		}
		var err error
		out, err = scanModelCredential(tx.QueryRow(ctx, `SELECT `+modelCredentialCols+` FROM model_credentials c WHERE c.id=$1`, c.ID))
		return err
	})
	return out, err
}

// UpdateModelCredential replaces a credential's settings. The secret is
// replaced only when EncSecret is non-nil.
func (s *Store) UpdateModelCredential(ctx context.Context, c *ModelCredential) (*ModelCredential, error) {
	var out *ModelCredential
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if c.IsDefault {
			if err := clearDefault(ctx, tx, c.OrgID, c.ID); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `
			UPDATE model_credentials SET name=$3, base_url=$4, auth_scheme=$5, model=$6, is_default=$7,
				enc_secret=coalesce($8, enc_secret), secret_hint=CASE WHEN $8::bytea IS NULL THEN secret_hint ELSE $9 END,
				updated_at=now()
			WHERE org_id=$1 AND id=$2`,
			c.OrgID, c.ID, c.Name, c.BaseURL, c.AuthScheme, c.Model, c.IsDefault, c.EncSecret, c.SecretHint)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		out, err = scanModelCredential(tx.QueryRow(ctx, `SELECT `+modelCredentialCols+` FROM model_credentials c WHERE c.id=$1`, c.ID))
		return err
	})
	return out, err
}

// DeleteModelCredential removes a credential. Rules and queued runs that
// named it lose the reference.
func (s *Store) DeleteModelCredential(ctx context.Context, orgID, id string) error {
	return s.deleteOwned(ctx, "model_credentials", orgID, id)
}

// ModelCredentialUsed records that a review used a credential.
func (s *Store) ModelCredentialUsed(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `UPDATE model_credentials SET last_used_at=now() WHERE id=$1`, id)
	return mapErr(err)
}
