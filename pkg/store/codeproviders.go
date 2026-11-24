package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// KindGitHub is the code provider kind for GitHub.
const KindGitHub = "github"

// Connection is one configured integration with a code provider. OrgID is nil
// for the connection shared by the whole instance. Secrets are stored sealed;
// this package never sees them in the clear.
type Connection struct {
	ID               string
	OrgID            *string
	Kind             string
	Name             string
	BaseURL          string
	APIURL           string
	ExternalID       string
	Slug             string
	OwnerLogin       string
	HTMLURL          string
	ClientID         string
	EncClientSecret  []byte
	EncPrivateKey    []byte
	EncWebhookSecret []byte
	WebhooksActive   bool
	CreatedBy        *string
	CreatedAt        time.Time
}

const connectionCols = `id, org_id, kind, name, base_url, api_url, external_id, slug, owner_login, html_url,
	client_id, enc_client_secret, enc_private_key, enc_webhook_secret, webhooks_active, created_by, created_at`

func scanConnection(row pgx.Row) (*Connection, error) {
	var c Connection
	if err := row.Scan(&c.ID, &c.OrgID, &c.Kind, &c.Name, &c.BaseURL, &c.APIURL, &c.ExternalID, &c.Slug, &c.OwnerLogin,
		&c.HTMLURL, &c.ClientID, &c.EncClientSecret, &c.EncPrivateKey, &c.EncWebhookSecret, &c.WebhooksActive,
		&c.CreatedBy, &c.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

// InsertConnection stores a new connection. The ID must be set by the caller,
// because secrets are sealed against it before the row exists.
func (s *Store) InsertConnection(ctx context.Context, c *Connection) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `
		INSERT INTO code_provider_connections (id, org_id, kind, name, base_url, api_url, external_id, slug, owner_login,
			html_url, client_id, enc_client_secret, enc_private_key, enc_webhook_secret, webhooks_active, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) RETURNING `+connectionCols,
		c.ID, c.OrgID, c.Kind, c.Name, c.BaseURL, c.APIURL, c.ExternalID, c.Slug, c.OwnerLogin, c.HTMLURL,
		c.ClientID, c.EncClientSecret, c.EncPrivateKey, c.EncWebhookSecret, c.WebhooksActive, c.CreatedBy))
}

// UpdateConnection stores what can change on a connection after it is made:
// what the provider calls it, and its credentials. Which provider-side
// integration it is (kind, base URL, external ID) and who owns it never
// change.
func (s *Store) UpdateConnection(ctx context.Context, c *Connection) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `
		UPDATE code_provider_connections SET name=$2, slug=$3, owner_login=$4, html_url=$5, client_id=$6,
			enc_client_secret=$7, enc_private_key=$8, enc_webhook_secret=$9, webhooks_active=$10
		WHERE id=$1 RETURNING `+connectionCols,
		c.ID, c.Name, c.Slug, c.OwnerLogin, c.HTMLURL, c.ClientID,
		c.EncClientSecret, c.EncPrivateKey, c.EncWebhookSecret, c.WebhooksActive))
}

// NewID returns a fresh UUID from the database.
func (s *Store) NewID(ctx context.Context) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT gen_random_uuid()`).Scan(&id)
	return id, err
}

// ListConnections lists what an org can use: the instance connection first,
// then its own.
func (s *Store) ListConnections(ctx context.Context, orgID string) ([]*Connection, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+connectionCols+` FROM code_provider_connections
		WHERE org_id IS NULL OR org_id=$1 ORDER BY org_id IS NOT NULL, created_at`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Connection, error) { return scanConnection(row) })
}

// ConnectionForOrg returns a connection the org can use: its own or the
// instance one.
func (s *Store) ConnectionForOrg(ctx context.Context, orgID, id string) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `SELECT `+connectionCols+` FROM code_provider_connections
		WHERE id=$2 AND (org_id IS NULL OR org_id=$1)`, orgID, id))
}

// Connection returns a connection by ID without any tenant check. Only for
// flows that have already established which connection they act on.
func (s *Store) Connection(ctx context.Context, id string) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `SELECT `+connectionCols+` FROM code_provider_connections WHERE id=$1`, id))
}

// ConnectionByExternalID finds the connection a webhook is addressed to.
func (s *Store) ConnectionByExternalID(ctx context.Context, kind, externalID string) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `SELECT `+connectionCols+` FROM code_provider_connections
		WHERE kind=$1 AND external_id=$2 ORDER BY created_at LIMIT 1`, kind, externalID))
}

// InstanceConnection returns the instance-wide connection of a kind.
func (s *Store) InstanceConnection(ctx context.Context, kind string) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `SELECT `+connectionCols+` FROM code_provider_connections
		WHERE kind=$1 AND org_id IS NULL`, kind))
}

// DeleteConnection removes a connection and, by cascade, its installations,
// repositories and deliveries.
func (s *Store) DeleteConnection(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM code_provider_connections WHERE id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Setup is the state carried across a round trip to the provider.
type Setup struct {
	Purpose      string
	OrgID        string
	OrgSlug      string
	UserID       string
	ConnectionID *string
	InstanceWide bool
	BaseURL      string
	APIURL       string
}

// Setup purposes.
const (
	SetupManifest = "manifest"
	SetupInstall  = "install"
)

// CreateSetup stores flow state and returns the opaque value to send to the
// provider.
func (s *Store) CreateSetup(ctx context.Context, st Setup, ttl time.Duration) (string, error) {
	state := NewToken("")
	_, err := s.pool.Exec(ctx, `
		INSERT INTO connection_setups (state_hash, purpose, org_id, user_id, connection_id, instance_wide, base_url, api_url, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		HashToken(state), st.Purpose, st.OrgID, st.UserID, st.ConnectionID, st.InstanceWide, st.BaseURL, st.APIURL, time.Now().Add(ttl))
	if err != nil {
		return "", mapErr(err)
	}
	// Opportunistic cleanup; expired rows are never honoured anyway.
	_, _ = s.pool.Exec(ctx, `DELETE FROM connection_setups WHERE expires_at < now()`)
	return state, nil
}

// PeekSetup reads flow state without spending it, to learn which org to send
// the user back to when something fails.
func (s *Store) PeekSetup(ctx context.Context, state, purpose string) (*Setup, error) {
	var st Setup
	err := s.pool.QueryRow(ctx, `
		SELECT c.purpose, c.org_id, o.slug, c.user_id, c.connection_id, c.instance_wide, c.base_url, c.api_url
		FROM connection_setups c JOIN orgs o ON o.id=c.org_id
		WHERE c.state_hash=$1 AND c.purpose=$2 AND c.expires_at > now()`, HashToken(state), purpose).
		Scan(&st.Purpose, &st.OrgID, &st.OrgSlug, &st.UserID, &st.ConnectionID, &st.InstanceWide, &st.BaseURL, &st.APIURL)
	return &st, mapErr(err)
}

// ConsumeSetup spends flow state. It can be used once, by the user who
// started the flow, before it expires.
func (s *Store) ConsumeSetup(ctx context.Context, state, purpose, userID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM connection_setups
		WHERE state_hash=$1 AND purpose=$2 AND user_id=$3 AND expires_at > now()`, HashToken(state), purpose, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Installation is a connection granted access to one provider account.
type Installation struct {
	ID               string
	ConnectionID     string
	OrgID            string
	Kind             string
	ExternalID       string
	AccountName      string
	AccountType      string
	AccountAvatarURL string
	HTMLURL          string
	AllRepositories  bool
	Suspended        bool
	RepositoryCount  int32
	CreatedAt        time.Time
}

const installationCols = `i.id, i.connection_id, i.org_id, c.kind, i.external_id, i.account_name, i.account_type,
	i.account_avatar_url, i.html_url, i.all_repositories, i.suspended,
	(SELECT count(*) FROM repositories r WHERE r.installation_id=i.id), i.created_at`

const installationFrom = ` FROM installations i JOIN code_provider_connections c ON c.id=i.connection_id `

func scanInstallation(row pgx.Row) (*Installation, error) {
	var i Installation
	if err := row.Scan(&i.ID, &i.ConnectionID, &i.OrgID, &i.Kind, &i.ExternalID, &i.AccountName, &i.AccountType,
		&i.AccountAvatarURL, &i.HTMLURL, &i.AllRepositories, &i.Suspended, &i.RepositoryCount, &i.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &i, nil
}

// InstallationDetails is what the provider reports about an installation.
type InstallationDetails struct {
	ExternalID       string
	AccountName      string
	AccountType      string
	AccountAvatarURL string
	HTMLURL          string
	AllRepositories  bool
	Suspended        bool
}

// BindInstallation records an installation as belonging to an org, or
// refreshes it if that org already holds it. An installation held by another
// org yields ErrConflict: it is never moved between tenants implicitly.
func (s *Store) BindInstallation(ctx context.Context, connectionID, orgID string, d InstallationDetails) (*Installation, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO installations (connection_id, org_id, external_id, account_name, account_type, account_avatar_url,
			html_url, all_repositories, suspended)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (connection_id, external_id) DO UPDATE SET
			account_name=EXCLUDED.account_name, account_type=EXCLUDED.account_type,
			account_avatar_url=EXCLUDED.account_avatar_url, html_url=EXCLUDED.html_url,
			all_repositories=EXCLUDED.all_repositories, suspended=EXCLUDED.suspended
		WHERE installations.org_id=EXCLUDED.org_id
		RETURNING id`,
		connectionID, orgID, d.ExternalID, d.AccountName, d.AccountType, d.AccountAvatarURL, d.HTMLURL, d.AllRepositories, d.Suspended).Scan(&id)
	if err == pgx.ErrNoRows {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return scanInstallation(s.pool.QueryRow(ctx, `SELECT `+installationCols+installationFrom+`WHERE i.id=$1`, id))
}

// ListInstallations lists an org's installations.
func (s *Store) ListInstallations(ctx context.Context, orgID string) ([]*Installation, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+installationCols+installationFrom+`WHERE i.org_id=$1 ORDER BY i.account_name`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Installation, error) { return scanInstallation(row) })
}

// GetInstallation returns one installation of an org.
func (s *Store) GetInstallation(ctx context.Context, orgID, id string) (*Installation, error) {
	return scanInstallation(s.pool.QueryRow(ctx, `SELECT `+installationCols+installationFrom+`WHERE i.org_id=$1 AND i.id=$2`, orgID, id))
}

// InstallationByExternalID finds the installation a webhook refers to.
func (s *Store) InstallationByExternalID(ctx context.Context, connectionID, externalID string) (*Installation, error) {
	return scanInstallation(s.pool.QueryRow(ctx, `SELECT `+installationCols+installationFrom+
		`WHERE i.connection_id=$1 AND i.external_id=$2`, connectionID, externalID))
}

// DeleteInstallation unbinds an installation from an org.
func (s *Store) DeleteInstallation(ctx context.Context, orgID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM installations WHERE org_id=$1 AND id=$2`, orgID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Repository is a repository covered by an installation.
type Repository struct {
	ID             string
	OrgID          string
	InstallationID string
	Kind           string
	ExternalID     string
	FullName       string
	DefaultBranch  string
	Private        bool
	HTMLURL        string
	Enabled        bool
}

const repositoryCols = `r.id, r.org_id, r.installation_id, c.kind, r.external_id, r.full_name, r.default_branch,
	r.private, r.html_url, r.enabled`

const repositoryFrom = ` FROM repositories r JOIN installations i ON i.id=r.installation_id
	JOIN code_provider_connections c ON c.id=i.connection_id `

func scanRepository(row pgx.Row) (*Repository, error) {
	var r Repository
	if err := row.Scan(&r.ID, &r.OrgID, &r.InstallationID, &r.Kind, &r.ExternalID, &r.FullName, &r.DefaultBranch,
		&r.Private, &r.HTMLURL, &r.Enabled); err != nil {
		return nil, mapErr(err)
	}
	return &r, nil
}

// RepositoryDetails is what the provider reports about a repository.
type RepositoryDetails struct {
	ExternalID    string
	FullName      string
	DefaultBranch string
	Private       bool
	HTMLURL       string
}

// SyncRepositories makes the stored repositories of an installation match the
// provider's list. Repositories already known keep their enabled setting; new
// ones get enableNew; ones no longer covered are removed.
func (s *Store) SyncRepositories(ctx context.Context, inst *Installation, repos []RepositoryDetails, enableNew bool) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		keep := make([]string, 0, len(repos))
		for _, r := range repos {
			keep = append(keep, r.ExternalID)
			if _, err := tx.Exec(ctx, `
				INSERT INTO repositories (org_id, installation_id, external_id, full_name, default_branch, private, html_url, enabled)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT (installation_id, external_id) DO UPDATE SET
					full_name=EXCLUDED.full_name, default_branch=EXCLUDED.default_branch,
					private=EXCLUDED.private, html_url=EXCLUDED.html_url`,
				inst.OrgID, inst.ID, r.ExternalID, r.FullName, r.DefaultBranch, r.Private, r.HTMLURL, enableNew); err != nil {
				return mapErr(err)
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM repositories WHERE installation_id=$1 AND NOT (external_id = ANY($2))`, inst.ID, keep)
		return mapErr(err)
	})
}

// ListRepositories lists an org's repositories by name.
func (s *Store) ListRepositories(ctx context.Context, orgID string) ([]*Repository, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+repositoryCols+repositoryFrom+`WHERE r.org_id=$1 ORDER BY lower(r.full_name)`, orgID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Repository, error) { return scanRepository(row) })
}

// SetRepositoryEnabled turns reviews on or off for one repository of an org.
func (s *Store) SetRepositoryEnabled(ctx context.Context, orgID, id string, enabled bool) (*Repository, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE repositories SET enabled=$3 WHERE org_id=$1 AND id=$2`, orgID, id, enabled)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return scanRepository(s.pool.QueryRow(ctx, `SELECT `+repositoryCols+repositoryFrom+`WHERE r.org_id=$1 AND r.id=$2`, orgID, id))
}

// RepositoryEnabled reports whether a repository of an installation is known
// and has reviews turned on.
func (s *Store) RepositoryEnabled(ctx context.Context, installationID, externalID string) (known, enabled bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT enabled FROM repositories WHERE installation_id=$1 AND external_id=$2`,
		installationID, externalID).Scan(&enabled)
	if err == pgx.ErrNoRows {
		return false, false, nil
	}
	return err == nil, enabled, mapErr(err)
}

// Delivery is a received webhook.
type Delivery struct {
	ID           string
	ConnectionID string
	Kind         string
	DeliveryID   string
	OrgID        *string
	Event        string
	Action       string
	Repository   string
	Status       string
	Detail       string
	ReceivedAt   time.Time
}

// Delivery statuses.
const (
	DeliveryProcessed = "processed"
	DeliveryIgnored   = "ignored"
	DeliveryFailed    = "failed"
)

// RecordDelivery stores a delivery. A delivery ID seen before for the same
// connection yields ErrConflict, which is how redeliveries are detected.
func (s *Store) RecordDelivery(ctx context.Context, d *Delivery) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO webhook_deliveries (connection_id, delivery_id, org_id, event, action, repository, status, detail)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		d.ConnectionID, d.DeliveryID, d.OrgID, d.Event, d.Action, d.Repository, d.Status, d.Detail)
	return mapErr(err)
}

// DeliverySeen reports whether a delivery has already been recorded.
func (s *Store) DeliverySeen(ctx context.Context, connectionID, deliveryID string) (bool, error) {
	var seen bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM webhook_deliveries WHERE connection_id=$1 AND delivery_id=$2)`,
		connectionID, deliveryID).Scan(&seen)
	return seen, err
}

// ListDeliveries lists an org's most recent deliveries, newest first.
func (s *Store) ListDeliveries(ctx context.Context, orgID string, limit int) ([]*Delivery, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.connection_id, c.kind, d.delivery_id, d.org_id, d.event, d.action, d.repository, d.status, d.detail, d.received_at
		FROM webhook_deliveries d JOIN code_provider_connections c ON c.id=d.connection_id
		WHERE d.org_id=$1 ORDER BY d.received_at DESC LIMIT $2`, orgID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Delivery, error) {
		var d Delivery
		err := row.Scan(&d.ID, &d.ConnectionID, &d.Kind, &d.DeliveryID, &d.OrgID, &d.Event, &d.Action, &d.Repository, &d.Status, &d.Detail, &d.ReceivedAt)
		return &d, err
	})
}
