package store

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// Connection kinds. Both are GitHub; they differ in what faros acts as.
const (
	// KindGitHub is a GitHub App: installed on accounts, told about pull
	// requests by webhook.
	KindGitHub = "github"
	// KindGitHubUser is an ordinary GitHub account acting through a personal
	// access token. Its repositories are added by hand and polled.
	KindGitHubUser = "github_user"
)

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
	// EncToken is the sealed personal access token of a KindGitHubUser.
	EncToken []byte
	// TriggerLogins are the provider logins whose review commands a
	// KindGitHubUser connection acts on.
	TriggerLogins []string
	// TriggerLabels are the labels that ask a KindGitHubUser connection for
	// a review when one of TriggerLogins puts them on a pull request.
	TriggerLabels []string
	// PollIntervalSeconds is how often each repository of a KindGitHubUser
	// is polled, as its owner chose. 0 on insert means the default.
	PollIntervalSeconds int32
	// PollBackoffSeconds is the longer interval the server slowed down to
	// after the provider rate limited the token; 0 when it never had to.
	PollBackoffSeconds int32
	// PollLimitedAt is when the provider last rate limited the token.
	PollLimitedAt *time.Time
	// PollPausedUntil is when the provider said the limit lifts.
	PollPausedUntil *time.Time
	CreatedBy       *string
	CreatedAt       time.Time
}

// DefaultPollIntervalSeconds is how often a repository added by hand is
// polled unless the connection says otherwise.
const DefaultPollIntervalSeconds = 60

// EffectivePollSeconds is the polling interval in force: the chosen one, or
// the longer one the server slowed down to.
func (c *Connection) EffectivePollSeconds() int32 {
	return max(c.PollIntervalSeconds, c.PollBackoffSeconds)
}

const connectionCols = `id, org_id, kind, name, base_url, api_url, external_id, slug, owner_login, html_url,
	client_id, enc_client_secret, enc_private_key, enc_webhook_secret, webhooks_active, enc_token, trigger_logins,
	trigger_labels, poll_interval_seconds, poll_backoff_seconds, poll_limited_at, poll_paused_until, created_by, created_at`

func scanConnection(row pgx.Row) (*Connection, error) {
	var c Connection
	if err := row.Scan(&c.ID, &c.OrgID, &c.Kind, &c.Name, &c.BaseURL, &c.APIURL, &c.ExternalID, &c.Slug, &c.OwnerLogin,
		&c.HTMLURL, &c.ClientID, &c.EncClientSecret, &c.EncPrivateKey, &c.EncWebhookSecret, &c.WebhooksActive,
		&c.EncToken, &c.TriggerLogins, &c.TriggerLabels, &c.PollIntervalSeconds, &c.PollBackoffSeconds, &c.PollLimitedAt,
		&c.PollPausedUntil, &c.CreatedBy, &c.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

// InsertConnection stores a new connection. The ID must be set by the caller,
// because secrets are sealed against it before the row exists.
func (s *Store) InsertConnection(ctx context.Context, c *Connection) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `
		INSERT INTO code_provider_connections (id, org_id, kind, name, base_url, api_url, external_id, slug, owner_login,
			html_url, client_id, enc_client_secret, enc_private_key, enc_webhook_secret, webhooks_active, created_by,
			enc_token, trigger_logins, poll_interval_seconds, trigger_labels)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,coalesce($18::text[], '{}'),
			coalesce(nullif($19::integer, 0), `+strconv.Itoa(DefaultPollIntervalSeconds)+`),
			coalesce($20::text[], '{}'))
		RETURNING `+connectionCols,
		c.ID, c.OrgID, c.Kind, c.Name, c.BaseURL, c.APIURL, c.ExternalID, c.Slug, c.OwnerLogin, c.HTMLURL,
		c.ClientID, c.EncClientSecret, c.EncPrivateKey, c.EncWebhookSecret, c.WebhooksActive, c.CreatedBy,
		c.EncToken, c.TriggerLogins, c.PollIntervalSeconds, c.TriggerLabels))
}

// UpdateConnection stores what can change on a connection after it is made:
// what the provider calls it, its credentials and its polling. Which provider-side
// integration it is (kind, base URL, external ID) and who owns it never
// change.
//
// A label asks for a review from the moment it is set here: labelling that
// happened before is not acted on late.
func (s *Store) UpdateConnection(ctx context.Context, c *Connection) (*Connection, error) {
	var stored *Connection
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var before []string
		if err := tx.QueryRow(ctx, `SELECT trigger_labels FROM code_provider_connections WHERE id=$1 FOR UPDATE`, c.ID).Scan(&before); err != nil {
			return mapErr(err)
		}
		var err error
		if stored, err = updateConnection(ctx, tx, c); err != nil {
			return err
		}
		if slices.Equal(before, stored.TriggerLabels) {
			return nil
		}
		// With labels set before, events were read up to the cursor, and the
		// next poll reads those of the cursor's second again. Stepping past
		// it keeps a label added now from acting on them, without dropping
		// what happened since the last poll.
		_, err = tx.Exec(ctx, `
			UPDATE repositories SET poll_event_etag='',
				poll_event_cursor = CASE WHEN $2 THEN now() ELSE poll_event_cursor + interval '1 second' END
			WHERE installation_id IN (SELECT id FROM installations WHERE connection_id=$1)`,
			c.ID, len(before) == 0)
		return mapErr(err)
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

func updateConnection(ctx context.Context, tx pgx.Tx, c *Connection) (*Connection, error) {
	return scanConnection(tx.QueryRow(ctx, `
		UPDATE code_provider_connections SET name=$2, slug=$3, owner_login=$4, html_url=$5, client_id=$6,
			enc_client_secret=$7, enc_private_key=$8, enc_webhook_secret=$9, webhooks_active=$10,
			enc_token=$11, trigger_logins=coalesce($12::text[], '{}'),
			poll_interval_seconds=$13, poll_backoff_seconds=$14, poll_limited_at=$15, poll_paused_until=$16,
			trigger_labels=coalesce($17::text[], '{}')
		WHERE id=$1 RETURNING `+connectionCols,
		c.ID, c.Name, c.Slug, c.OwnerLogin, c.HTMLURL, c.ClientID,
		c.EncClientSecret, c.EncPrivateKey, c.EncWebhookSecret, c.WebhooksActive, c.EncToken, c.TriggerLogins,
		c.PollIntervalSeconds, c.PollBackoffSeconds, c.PollLimitedAt, c.PollPausedUntil, c.TriggerLabels))
}

// SlowConnectionPolling records that the provider rate limited a connection's
// token, and makes it poll half as often, up to once per maxSeconds (or its
// chosen interval, if that is longer). until, when set, is when the provider
// said the limit lifts; nothing is polled before then.
//
// One exhausted limit fails every repository polled around that moment, so
// the interval grows at most once per interval in force.
func (s *Store) SlowConnectionPolling(ctx context.Context, id string, until *time.Time, maxSeconds int32) (*Connection, error) {
	return scanConnection(s.pool.QueryRow(ctx, `
		UPDATE code_provider_connections SET
			poll_backoff_seconds = CASE
				WHEN poll_limited_at IS NULL
					OR poll_limited_at < now() - make_interval(secs => greatest(poll_interval_seconds, poll_backoff_seconds))
				THEN least(greatest(poll_interval_seconds, poll_backoff_seconds) * 2, greatest($3::integer, poll_interval_seconds))
				ELSE poll_backoff_seconds END,
			poll_limited_at = now(),
			poll_paused_until = coalesce($2, poll_paused_until)
		WHERE id=$1 RETURNING `+connectionCols, id, until, maxSeconds))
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
	// AutoReview says pull requests are reviewed when opened or updated,
	// without being asked. It is false for a repository added by hand.
	AutoReview bool
	// FollowUpIssues says a follow-up that waits for a merge is tracked as an
	// issue in the repository.
	FollowUpIssues bool
	// PolledAt and PollError describe the last poll of a repository added by
	// hand. PolledAt is nil before the first one and for an app's repository.
	PolledAt  *time.Time
	PollError string
	// ItemsTracked says the repository's issues and pull requests are copied
	// (see items.go). ItemsSyncedAt and ItemsSyncError describe the last copy.
	ItemsTracked   bool
	ItemsSyncedAt  *time.Time
	ItemsSyncError string
}

// Manual reports whether the repository was added by hand to a connection
// that cannot list its repositories, rather than read from an installation.
func (r *Repository) Manual() bool { return r.Kind == KindGitHubUser }

const repositoryCols = `r.id, r.org_id, r.installation_id, c.kind, r.external_id, r.full_name, r.default_branch,
	r.private, r.html_url, r.enabled, r.polled_at, r.poll_error, r.auto_review AND c.kind <> 'github_user', r.follow_up_issues,
	r.items_tracked, r.items_synced_at, r.items_sync_error`

const repositoryFrom = ` FROM repositories r JOIN installations i ON i.id=r.installation_id
	JOIN code_provider_connections c ON c.id=i.connection_id `

func scanRepository(row pgx.Row) (*Repository, error) {
	var r Repository
	if err := row.Scan(&r.ID, &r.OrgID, &r.InstallationID, &r.Kind, &r.ExternalID, &r.FullName, &r.DefaultBranch,
		&r.Private, &r.HTMLURL, &r.Enabled, &r.PolledAt, &r.PollError, &r.AutoReview, &r.FollowUpIssues,
		&r.ItemsTracked, &r.ItemsSyncedAt, &r.ItemsSyncError); err != nil {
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
				INSERT INTO repositories (org_id, installation_id, external_id, full_name, default_branch, private, html_url, enabled, items_tracked)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)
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
	// Turning reviews back on starts polling from now, so commands written
	// and labels applied while they were off are not acted on late.
	tag, err := s.pool.Exec(ctx, `UPDATE repositories SET
			poll_cursor = CASE WHEN $3 AND NOT enabled THEN now() ELSE poll_cursor END,
			poll_etag = CASE WHEN $3 AND NOT enabled THEN '' ELSE poll_etag END,
			poll_event_cursor = CASE WHEN $3 AND NOT enabled THEN now() ELSE poll_event_cursor END,
			poll_event_etag = CASE WHEN $3 AND NOT enabled THEN '' ELSE poll_event_etag END,
			enabled=$3
		WHERE org_id=$1 AND id=$2`, orgID, id, enabled)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return scanRepository(s.pool.QueryRow(ctx, `SELECT `+repositoryCols+repositoryFrom+`WHERE r.org_id=$1 AND r.id=$2`, orgID, id))
}

// GetRepository returns one repository of an org.
func (s *Store) GetRepository(ctx context.Context, orgID, id string) (*Repository, error) {
	return scanRepository(s.pool.QueryRow(ctx, `SELECT `+repositoryCols+repositoryFrom+`WHERE r.org_id=$1 AND r.id=$2`, orgID, id))
}

// SetRepositoryAutoReview says whether pull requests of a repository are
// reviewed without being asked.
func (s *Store) SetRepositoryAutoReview(ctx context.Context, orgID, id string, auto bool) (*Repository, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE repositories SET auto_review=$3 WHERE org_id=$1 AND id=$2`, orgID, id, auto)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetRepository(ctx, orgID, id)
}

// SetRepositoryFollowUpIssues says whether a follow-up that waits for a
// merge is tracked as an issue in the repository.
func (s *Store) SetRepositoryFollowUpIssues(ctx context.Context, orgID, id string, on bool) (*Repository, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE repositories SET follow_up_issues=$3 WHERE org_id=$1 AND id=$2`, orgID, id, on)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetRepository(ctx, orgID, id)
}

// ImportRepository adds one repository by hand to an installation whose
// provider cannot list them, or refreshes its details if it is already there.
// A new one has reviews on, since adding it was the request to review it, and
// starts polling from now: comments made before it was added are not read.
func (s *Store) ImportRepository(ctx context.Context, inst *Installation, d RepositoryDetails) (*Repository, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO repositories (org_id, installation_id, external_id, full_name, default_branch, private, html_url,
			enabled, poll_cursor, items_tracked)
		VALUES ($1,$2,$3,$4,$5,$6,$7,true,now(),true)
		ON CONFLICT (installation_id, external_id) DO UPDATE SET
			full_name=EXCLUDED.full_name, default_branch=EXCLUDED.default_branch,
			private=EXCLUDED.private, html_url=EXCLUDED.html_url
		RETURNING id`,
		inst.OrgID, inst.ID, d.ExternalID, d.FullName, d.DefaultBranch, d.Private, d.HTMLURL).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return scanRepository(s.pool.QueryRow(ctx, `SELECT `+repositoryCols+repositoryFrom+`WHERE r.id=$1`, id))
}

// DeleteRepository forgets one repository of an org, with its runs.
func (s *Store) DeleteRepository(ctx context.Context, orgID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM repositories WHERE org_id=$1 AND id=$2`, orgID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RepositoryPoll is a repository that is due to be polled.
type RepositoryPoll struct {
	ID           string
	OrgID        string
	ConnectionID string
	// Cursor is the time up to which comments were read.
	Cursor time.Time
	// ETag is from the last answer for this cursor; empty when there is none.
	ETag string
	// ReviewETag is the same for the comments on lines of the diff.
	ReviewETag string
	// EventCursor and EventETag are the same for the repository's issue
	// events, which are only read while the connection has TriggerLabels.
	EventCursor time.Time
	EventETag   string
}

// ClaimRepositoriesToPoll returns repositories added by hand, with reviews
// on, that are due by their connection's polling interval, and marks them
// polled now. Marking is what keeps several servers from polling the same
// repository. A connection the provider has rate limited is left alone until
// the limit lifts.
func (s *Store) ClaimRepositoriesToPoll(ctx context.Context, limit int) ([]RepositoryPoll, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE repositories SET polled_at=now() WHERE id IN (
			SELECT r.id FROM repositories r
			JOIN installations i ON i.id=r.installation_id
			JOIN code_provider_connections c ON c.id=i.connection_id
			WHERE c.kind=$1 AND r.enabled
				AND (c.poll_paused_until IS NULL OR c.poll_paused_until < now())
				AND (r.polled_at IS NULL OR r.polled_at < now()
					- make_interval(secs => greatest(c.poll_interval_seconds, c.poll_backoff_seconds)))
			ORDER BY r.polled_at NULLS FIRST LIMIT $2
			FOR UPDATE OF r SKIP LOCKED)
		RETURNING id`,
		KindGitHubUser, limit)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	due := make([]RepositoryPoll, 0, len(ids))
	for _, id := range ids {
		p, err := s.RepositoryPollState(ctx, id)
		if err == ErrNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		due = append(due, *p)
	}
	return due, nil
}

// RepositoryPollState returns where the next poll of a repository starts.
func (s *Store) RepositoryPollState(ctx context.Context, id string) (*RepositoryPoll, error) {
	var p RepositoryPoll
	err := s.pool.QueryRow(ctx, `
		SELECT r.id, r.org_id, i.connection_id, coalesce(r.poll_cursor, r.created_at), r.poll_etag, r.poll_review_etag,
			r.poll_event_cursor, r.poll_event_etag
		FROM repositories r JOIN installations i ON i.id=r.installation_id WHERE r.id=$1`, id).
		Scan(&p.ID, &p.OrgID, &p.ConnectionID, &p.Cursor, &p.ETag, &p.ReviewETag, &p.EventCursor, &p.EventETag)
	return &p, mapErr(err)
}

// SetRepositoryPoll records the outcome of a poll: where the next one starts
// and what went wrong, if anything. The event cursor never moves back, so a
// poll that was under way when labels were set does not undo their start.
func (s *Store) SetRepositoryPoll(ctx context.Context, next RepositoryPoll, pollError string) error {
	_, err := s.pool.Exec(ctx, `UPDATE repositories SET poll_cursor=$2, poll_etag=$3, poll_review_etag=$4, poll_error=$5,
			poll_event_cursor=greatest(poll_event_cursor, $6), poll_event_etag=$7
		WHERE id=$1`,
		next.ID, next.Cursor, next.ETag, next.ReviewETag, pollError, next.EventCursor, next.EventETag)
	return mapErr(err)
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
