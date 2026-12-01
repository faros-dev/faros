package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// Formats a digest's webhook understands.
const (
	FormatJSON    = "json"
	FormatSlack   = "slack"
	FormatDiscord = "discord"
)

// DigestRepository is one repository a digest watches. What involves the
// login is always told; the switches add what a maintainer wants too.
type DigestRepository struct {
	FullName string `json:"full_name"`
	// PullRequests and Issues tell about everything opened, by anyone.
	PullRequests bool `json:"prs,omitempty"`
	Issues       bool `json:"issues,omitempty"`
	// Unreviewed tells about every pull request nobody has reviewed, not
	// only the login's own.
	Unreviewed bool `json:"unreviewed,omitempty"`
}

// Digest is a scheduled message about what needs a person in the
// repositories it names; see DESIGN.md, Digests.
type Digest struct {
	ID           string
	OrgID        string
	ConnectionID string
	// ConnectionName, ConnectionKind and ConnectionLogin describe the
	// connection whose token reads the repositories. ConnectionLogin is the
	// account of a GitHub user connection, empty for an app.
	ConnectionName  string
	ConnectionKind  string
	ConnectionLogin string
	Name            string
	Login           string
	Repositories    []DigestRepository
	Prompt          string
	// IntervalSeconds is the schedule when positive. Otherwise Times
	// ("HH:MM") on Weekdays (0 Sunday to 6 Saturday) in TimeZone.
	IntervalSeconds    int32
	Times              []string
	Weekdays           []int32
	TimeZone           string
	StaleAfterSeconds  int32
	RemindEverySeconds int32
	WebhookURL         string
	// EncWebhookSecret is sealed by the caller; nil when there is none.
	EncWebhookSecret []byte
	Format           string
	Enabled          bool
	CursorAt         time.Time
	NextDueAt        *time.Time
	CheckedAt        *time.Time
	LastRunID        *string
	LastSentAt       *time.Time
	LastError        string
	// LookedAt is when the digest was last looked at and LastOutcome what
	// came of it: a run queued, nothing new to say, or the problem.
	LookedAt    *time.Time
	LastOutcome string
	CreatedBy   *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Location is the digest's time zone, UTC when it cannot be loaded.
func (d *Digest) Location() *time.Location {
	if loc, err := time.LoadLocation(d.TimeZone); err == nil && d.TimeZone != "" {
		return loc
	}
	return time.UTC
}

const digestCols = `d.id, d.org_id, d.connection_id, c.name, c.kind, c.slug, d.name, d.login, d.repositories, d.prompt,
	d.interval_seconds, d.times, d.weekdays, d.time_zone, d.stale_after_seconds, d.remind_every_seconds,
	d.webhook_url, d.enc_webhook_secret, d.format, d.enabled, d.cursor_at, d.next_due_at, d.checked_at,
	d.last_run_id, d.last_sent_at, d.last_error, d.created_by, d.created_at, d.updated_at, d.looked_at, d.last_outcome`

const digestFrom = ` FROM digests d JOIN code_provider_connections c ON c.id=d.connection_id `

func scanDigest(row pgx.Row) (*Digest, error) {
	var d Digest
	var repos []byte
	if err := row.Scan(&d.ID, &d.OrgID, &d.ConnectionID, &d.ConnectionName, &d.ConnectionKind, &d.ConnectionLogin,
		&d.Name, &d.Login, &repos, &d.Prompt, &d.IntervalSeconds, &d.Times, &d.Weekdays, &d.TimeZone,
		&d.StaleAfterSeconds, &d.RemindEverySeconds, &d.WebhookURL, &d.EncWebhookSecret, &d.Format, &d.Enabled,
		&d.CursorAt, &d.NextDueAt, &d.CheckedAt, &d.LastRunID, &d.LastSentAt, &d.LastError, &d.CreatedBy,
		&d.CreatedAt, &d.UpdatedAt, &d.LookedAt, &d.LastOutcome); err != nil {
		return nil, mapErr(err)
	}
	if len(repos) > 0 {
		if err := json.Unmarshal(repos, &d.Repositories); err != nil {
			return nil, err
		}
	}
	if d.ConnectionKind != KindGitHubUser {
		d.ConnectionLogin = ""
	}
	return &d, nil
}

func collectDigests(rows pgx.Rows, err error) ([]*Digest, error) {
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Digest, error) { return scanDigest(row) })
}

func digestRepositoriesJSON(repos []DigestRepository) ([]byte, error) {
	if repos == nil {
		repos = []DigestRepository{}
	}
	return json.Marshal(repos)
}

// InsertDigest creates a digest, under d.ID when that is set (the caller
// sealed the webhook secret under it) and a new ID otherwise. A name the org
// already uses yields ErrConflict.
func (s *Store) InsertDigest(ctx context.Context, d *Digest) (*Digest, error) {
	repos, err := digestRepositoriesJSON(d.Repositories)
	if err != nil {
		return nil, err
	}
	if d.Format == "" {
		d.Format = FormatJSON
	}
	if d.TimeZone == "" {
		d.TimeZone = "UTC"
	}
	var id string
	err = s.pool.QueryRow(ctx, `
		INSERT INTO digests (id, org_id, connection_id, name, login, repositories, prompt, interval_seconds, times, weekdays,
			time_zone, stale_after_seconds, remind_every_seconds, webhook_url, enc_webhook_secret, format, enabled,
			next_due_at, created_by)
		VALUES (coalesce($19::uuid, gen_random_uuid()),$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18) RETURNING id`,
		d.OrgID, d.ConnectionID, d.Name, d.Login, repos, d.Prompt, d.IntervalSeconds, nonNil(d.Times),
		nonNilInts(d.Weekdays), d.TimeZone, d.StaleAfterSeconds, d.RemindEverySeconds, d.WebhookURL,
		d.EncWebhookSecret, d.Format, d.Enabled, d.NextDueAt, d.CreatedBy, nullableID(d.ID)).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetDigest(ctx, d.OrgID, id)
}

// UpdateDigest replaces a digest's settings. The webhook secret is replaced
// only with replaceSecret; the schedule's next due time is taken from d, as
// the caller computes it from the new schedule. The cursor and what was said
// are kept.
func (s *Store) UpdateDigest(ctx context.Context, d *Digest, replaceSecret bool) (*Digest, error) {
	repos, err := digestRepositoriesJSON(d.Repositories)
	if err != nil {
		return nil, err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE digests SET connection_id=$3, name=$4, login=$5, repositories=$6, prompt=$7, interval_seconds=$8,
			times=$9, weekdays=$10, time_zone=$11, stale_after_seconds=$12, remind_every_seconds=$13, webhook_url=$14,
			enc_webhook_secret = CASE WHEN $15 THEN $16 ELSE enc_webhook_secret END, format=$17, enabled=$18,
			next_due_at=$19, last_error='', updated_at=now()
		WHERE org_id=$1 AND id=$2`,
		d.OrgID, d.ID, d.ConnectionID, d.Name, d.Login, repos, d.Prompt, d.IntervalSeconds, nonNil(d.Times),
		nonNilInts(d.Weekdays), d.TimeZone, d.StaleAfterSeconds, d.RemindEverySeconds, d.WebhookURL,
		replaceSecret, d.EncWebhookSecret, d.Format, d.Enabled, d.NextDueAt)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetDigest(ctx, d.OrgID, d.ID)
}

// GetDigest returns one digest of an org.
func (s *Store) GetDigest(ctx context.Context, orgID, id string) (*Digest, error) {
	return scanDigest(s.pool.QueryRow(ctx, `SELECT `+digestCols+digestFrom+`WHERE d.org_id=$1 AND d.id=$2`, orgID, id))
}

// ListDigests lists an org's digests by name.
func (s *Store) ListDigests(ctx context.Context, orgID string) ([]*Digest, error) {
	return collectDigests(s.pool.Query(ctx, `SELECT `+digestCols+digestFrom+`WHERE d.org_id=$1 ORDER BY lower(d.name)`, orgID))
}

// DeleteDigest removes a digest with its runs, items and deliveries.
func (s *Store) DeleteDigest(ctx context.Context, orgID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM digests WHERE org_id=$1 AND id=$2`, orgID, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimDueDigests returns the enabled digests whose time has come and that
// have no run in flight, and marks them looked at, which keeps several
// servers from taking the same one for lease.
func (s *Store) ClaimDueDigests(ctx context.Context, lease time.Duration, limit int) ([]*Digest, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE digests SET checked_at=now() WHERE id IN (
			SELECT d.id FROM digests d
			WHERE d.enabled AND (d.next_due_at IS NULL OR d.next_due_at <= now())
				AND (d.checked_at IS NULL OR d.checked_at < now() - $1::interval)
				AND NOT EXISTS (SELECT 1 FROM runs u WHERE u.digest_id=d.id AND u.status IN ('queued','running'))
			ORDER BY d.next_due_at NULLS FIRST LIMIT $2
			FOR UPDATE SKIP LOCKED)
		RETURNING id, org_id`, lease, limit)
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
	out := make([]*Digest, 0, len(keys))
	for _, k := range keys {
		d, err := s.GetDigest(ctx, k.orgID, k.id)
		if err == ErrNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// ClaimDigest takes a digest for one look outside the schedule, the way
// ClaimDueDigests takes due ones: it reports false when another look holds
// it, for lease, or a run of it is in flight.
func (s *Store) ClaimDigest(ctx context.Context, id string, lease time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE digests SET checked_at=now()
		WHERE id=$1 AND (checked_at IS NULL OR checked_at < now() - $2::interval)
			AND NOT EXISTS (SELECT 1 FROM runs u WHERE u.digest_id=digests.id AND u.status IN ('queued','running'))`, id, lease)
	if err != nil {
		return false, mapErr(err)
	}
	return tag.RowsAffected() > 0, nil
}

// SetDigestLooked records the outcome of a look: when the next one is due,
// how far was read when nothing had to be said (nil keeps the cursor), what
// went wrong, if anything, and in a word what came of it. It also releases
// the claim on the digest.
func (s *Store) SetDigestLooked(ctx context.Context, id string, nextDue *time.Time, cursor *time.Time, lastError, outcome string) error {
	_, err := s.pool.Exec(ctx, `UPDATE digests SET next_due_at=$2, cursor_at=coalesce($3, cursor_at), last_error=$4,
		looked_at=now(), last_outcome=$5, checked_at=NULL WHERE id=$1`, id, nextDue, cursor, lastError, outcome)
	return mapErr(err)
}

// SetDigestRun records the run that is producing the digest's message.
func (s *Store) SetDigestRun(ctx context.Context, id, runID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE digests SET last_run_id=$2 WHERE id=$1`, id, runID)
	return mapErr(err)
}

// DigestSent records that the message of a run was sent, or had nothing to
// send: everything before cursor is now told.
func (s *Store) DigestSent(ctx context.Context, id string, cursor, at time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE digests SET cursor_at=greatest(cursor_at, $2), last_sent_at=$3, last_error=''
		WHERE id=$1`, id, cursor, at)
	return mapErr(err)
}

// SetDigestError records why a run of the digest did not end in a message.
func (s *Store) SetDigestError(ctx context.Context, id, lastError string) error {
	_, err := s.pool.Exec(ctx, `UPDATE digests SET last_error=$2 WHERE id=$1`, id, lastError)
	return mapErr(err)
}

// DigestItem is something a digest said, or remembers; see the digest_items
// migration.
type DigestItem struct {
	DigestID    string
	OrgID       string
	Key         string
	Kind        string
	Repository  string
	Number      int32
	Title       string
	URL         string
	FirstSeenAt time.Time
	LastSentAt  *time.Time
	Text        string
	// State is JSON kept by the server; "{}" when there is none.
	State []byte
}

const digestItemCols = `digest_id, org_id, key, kind, repository, number, title, url, first_seen_at, last_sent_at, text, state`

func scanDigestItem(row pgx.CollectableRow) (DigestItem, error) {
	var i DigestItem
	err := row.Scan(&i.DigestID, &i.OrgID, &i.Key, &i.Kind, &i.Repository, &i.Number, &i.Title, &i.URL, &i.FirstSeenAt,
		&i.LastSentAt, &i.Text, &i.State)
	return i, err
}

// ListDigestItems returns everything a digest remembers, oldest first.
func (s *Store) ListDigestItems(ctx context.Context, digestID string) ([]DigestItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+digestItemCols+` FROM digest_items WHERE digest_id=$1 ORDER BY first_seen_at, key`, digestID)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, scanDigestItem)
}

// UpsertDigestItems writes what the server learned: a new item is inserted,
// an existing one keeps when it was first seen and last said and takes the
// new title, URL and state.
func (s *Store) UpsertDigestItems(ctx context.Context, items []DigestItem) error {
	if len(items) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		for _, i := range items {
			state := i.State
			if len(state) == 0 {
				state = []byte("{}")
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO digest_items (digest_id, org_id, key, kind, repository, number, title, url, state)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (digest_id, key) DO UPDATE SET title=EXCLUDED.title, url=EXCLUDED.url, state=EXCLUDED.state`,
				i.DigestID, i.OrgID, i.Key, i.Kind, i.Repository, i.Number, i.Title, i.URL, state); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}

// MarkDigestItemsSent records what a sent message said about each item, at
// when. Items not yet known are created.
func (s *Store) MarkDigestItemsSent(ctx context.Context, items []DigestItem, at time.Time) error {
	if len(items) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		for _, i := range items {
			if _, err := tx.Exec(ctx, `
				INSERT INTO digest_items (digest_id, org_id, key, kind, repository, number, title, url, last_sent_at, text)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
				ON CONFLICT (digest_id, key) DO UPDATE SET last_sent_at=EXCLUDED.last_sent_at, text=EXCLUDED.text,
					title=EXCLUDED.title, url=EXCLUDED.url`,
				i.DigestID, i.OrgID, i.Key, i.Kind, i.Repository, i.Number, i.Title, i.URL, at, i.Text); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}

// ForgetDigestTarget drops everything a digest remembers about one pull
// request or issue, once it is closed.
func (s *Store) ForgetDigestTarget(ctx context.Context, digestID, repository string, number int32) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM digest_items WHERE digest_id=$1 AND repository=$2 AND number=$3`,
		digestID, repository, number)
	return mapErr(err)
}

// DigestDelivery is one attempt to hand a digest's message to its webhook.
type DigestDelivery struct {
	ID         string
	DigestID   string
	OrgID      string
	RunID      *string
	Attempt    int32
	StatusCode int32
	Response   string
	Error      string
	SentAt     time.Time
}

// InsertDigestDelivery records an attempt.
func (s *Store) InsertDigestDelivery(ctx context.Context, d *DigestDelivery) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO digest_deliveries (digest_id, org_id, run_id, attempt, status_code, response, error)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, d.DigestID, d.OrgID, d.RunID, d.Attempt, d.StatusCode, d.Response, d.Error)
	return mapErr(err)
}

// ListDigestDeliveries lists a digest's delivery attempts, newest first.
func (s *Store) ListDigestDeliveries(ctx context.Context, orgID, digestID string, limit int) ([]DigestDelivery, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, digest_id, org_id, run_id, attempt, status_code, response, error, sent_at
		FROM digest_deliveries WHERE org_id=$1 AND digest_id=$2 ORDER BY sent_at DESC LIMIT $3`, orgID, digestID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (DigestDelivery, error) {
		var d DigestDelivery
		err := row.Scan(&d.ID, &d.DigestID, &d.OrgID, &d.RunID, &d.Attempt, &d.StatusCode, &d.Response, &d.Error, &d.SentAt)
		return d, err
	})
}

// OrgSlug is the slug of an org, by ID.
func (s *Store) OrgSlug(ctx context.Context, orgID string) (string, error) {
	var slug string
	err := s.pool.QueryRow(ctx, `SELECT slug FROM orgs WHERE id=$1`, orgID).Scan(&slug)
	return slug, mapErr(err)
}

func nonNilInts(v []int32) []int32 {
	if v == nil {
		return []int32{}
	}
	return v
}
