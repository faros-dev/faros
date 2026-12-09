package store

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// User is a person who has signed in.
type User struct {
	ID            string
	Login         string
	Name          string
	Email         string
	AvatarURL     string
	InstanceAdmin bool
	CreatedAt     time.Time
}

const userCols = `id, login, name, email, avatar_url, instance_admin, created_at`

func scanUser(row pgx.Row) (*User, error) {
	var u User
	if err := row.Scan(&u.ID, &u.Login, &u.Name, &u.Email, &u.AvatarURL, &u.InstanceAdmin, &u.CreatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &u, nil
}

// ProviderDev is the identity provider of the development login.
const ProviderDev = "dev"

// SignInParams describes the identity asserted by a sign-in provider.
type SignInParams struct {
	// Provider is the identity provider's ID, such as "github".
	Provider string
	// Subject is the provider's stable ID for the account. It must not be a
	// name the account holder can change.
	Subject   string
	Login     string
	Name      string
	Email     string
	AvatarURL string
}

// SignIn creates or updates the user behind an identity. A new user gets a
// personal org, and the first user of an instance becomes instance admin.
//
// Logins are unique on the instance without regard to case, as GitHub's are.
// The identity remembers the name the provider itself uses for the account,
// which is the login unless somebody else held it here first.
func (s *Store) SignIn(ctx context.Context, p SignInParams) (*User, error) {
	var user *User
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var userID string
		err := mapErr(tx.QueryRow(ctx, `SELECT user_id FROM identities WHERE provider=$1 AND subject=$2`, p.Provider, p.Subject).Scan(&userID))
		if err == nil {
			if _, err := tx.Exec(ctx, `UPDATE identities SET login=$3 WHERE provider=$1 AND subject=$2`, p.Provider, p.Subject, p.Login); err != nil {
				return err
			}
			// Follow a rename at the provider, unless another user holds the new login.
			user, err = scanUser(tx.QueryRow(ctx, `
				UPDATE users SET name=$3, email=$4, avatar_url=$5,
				    login = CASE WHEN EXISTS (SELECT 1 FROM users o WHERE lower(o.login)=lower($2) AND o.id<>$1) THEN login ELSE $2 END
				WHERE id=$1 RETURNING `+userCols,
				userID, p.Login, p.Name, p.Email, p.AvatarURL))
			return err
		}
		if err != ErrNotFound {
			return err
		}

		// Serialise first-user detection and login allocation.
		if _, err := tx.Exec(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
			return err
		}
		// Logins are unique per instance. Two providers can know different
		// people by the same name, so the later one gets a suffix.
		login, err := freeName(ctx, tx, `SELECT EXISTS(SELECT 1 FROM users WHERE lower(login)=lower($1))`, p.Login)
		if err != nil {
			return err
		}
		user, err = scanUser(tx.QueryRow(ctx,
			`INSERT INTO users (login, name, email, avatar_url, instance_admin)
			 VALUES ($1,$2,$3,$4,$5) RETURNING `+userCols,
			login, p.Name, p.Email, p.AvatarURL, count == 0))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO identities (provider, subject, user_id, login) VALUES ($1,$2,$3,$4)`,
			p.Provider, p.Subject, user.ID, p.Login); err != nil {
			return mapErr(err)
		}

		base := Slugify(login)
		if base == "new" {
			base = "new-org"
		}
		slug, err := freeName(ctx, tx, `SELECT EXISTS(SELECT 1 FROM orgs WHERE slug=$1)`, base)
		if err != nil {
			return err
		}
		var orgID string
		if err := tx.QueryRow(ctx,
			`INSERT INTO orgs (slug, name, personal) VALUES ($1,$2,true) RETURNING id`,
			slug, login).Scan(&orgID); err != nil {
			return mapErr(err)
		}
		_, err = tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1,$2,'owner')`, orgID, user.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

var slugRE = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify makes a URL-safe org slug from arbitrary text.
func Slugify(s string) string {
	slug := strings.Trim(slugRE.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if slug == "" {
		slug = "org"
	}
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	return slug
}

// ValidSlug reports whether s is acceptable as an org slug.
func ValidSlug(s string) bool {
	return s != "" && s != "new" && Slugify(s) == s
}

// freeName returns base, or base with the lowest numeric suffix for which the
// existence query is false.
func freeName(ctx context.Context, tx pgx.Tx, existsQuery, base string) (string, error) {
	name := base
	for i := 2; i < 1000; i++ {
		var taken bool
		if err := tx.QueryRow(ctx, existsQuery, name).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return name, nil
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return "", fmt.Errorf("no free name for %q", base)
}

// UserByLogin looks a user up by login, without regard to case.
func (s *Store) UserByLogin(ctx context.Context, login string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE lower(login)=lower($1)`, login))
}

// Identity is one way a user signs in: the provider, its stable ID for the
// account, and the name the provider knows the account by.
type Identity struct {
	Provider string
	Subject  string
	Login    string
}

// Identities lists how a user signs in.
func (s *Store) Identities(ctx context.Context, userID string) ([]Identity, error) {
	rows, err := s.pool.Query(ctx, `SELECT provider, subject, login FROM identities WHERE user_id=$1 ORDER BY provider, subject`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Identity, error) {
		var i Identity
		err := row.Scan(&i.Provider, &i.Subject, &i.Login)
		return i, err
	})
}

// CreateSession stores a browser session and returns its secret.
func (s *Store) CreateSession(ctx context.Context, userID, userAgent string, ttl time.Duration) (string, error) {
	token := NewToken("rgs_")
	_, err := s.pool.Exec(ctx,
		`INSERT INTO sessions (user_id, token_hash, user_agent, expires_at) VALUES ($1,$2,$3,$4)`,
		userID, HashToken(token), userAgent, time.Now().Add(ttl))
	return token, err
}

// UserBySession resolves a session secret and records that it was used.
func (s *Store) UserBySession(ctx context.Context, token string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		WITH s AS (
			UPDATE sessions SET last_seen_at=now()
			WHERE token_hash=$1 AND expires_at > now() RETURNING user_id)
		SELECT `+userCols+` FROM users WHERE id=(SELECT user_id FROM s)`, HashToken(token)))
}

// DeleteSession ends a session.
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash=$1`, HashToken(token))
	return err
}

// APIToken is a long-lived credential for the CLI and scripts.
type APIToken struct {
	ID         string
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// UserByAPIToken resolves an API token and records that it was used.
func (s *Store) UserByAPIToken(ctx context.Context, token string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		WITH t AS (
			UPDATE api_tokens SET last_used_at=now() WHERE token_hash=$1 RETURNING user_id)
		SELECT `+userCols+` FROM users WHERE id=(SELECT user_id FROM t)`, HashToken(token)))
}

// ListAPITokens lists a user's tokens, newest first.
func (s *Store) ListAPITokens(ctx context.Context, userID string) ([]APIToken, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, created_at, last_used_at FROM api_tokens WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (APIToken, error) {
		var t APIToken
		err := row.Scan(&t.ID, &t.Name, &t.CreatedAt, &t.LastUsedAt)
		return t, err
	})
}

// DeleteAPIToken revokes one of the user's tokens.
func (s *Store) DeleteAPIToken(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM api_tokens WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CLILogin is a pending or approved CLI login request.
type CLILogin struct {
	UserCode    string
	MachineName string
	Approved    bool
	ExpiresAt   time.Time
}

// CreateCLILogin starts a CLI login and returns the user code and poll secret.
func (s *Store) CreateCLILogin(ctx context.Context, machineName string, ttl time.Duration) (login *CLILogin, pollToken string, err error) {
	pollToken = NewToken("rgp_")
	login = &CLILogin{UserCode: NewUserCode(), MachineName: machineName, ExpiresAt: time.Now().Add(ttl)}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO cli_logins (user_code, poll_token_hash, machine_name, expires_at) VALUES ($1,$2,$3,$4)`,
		login.UserCode, HashToken(pollToken), machineName, login.ExpiresAt)
	return login, pollToken, mapErr(err)
}

// GetCLILogin returns an unexpired, unconsumed login by its user code.
func (s *Store) GetCLILogin(ctx context.Context, userCode string) (*CLILogin, error) {
	var l CLILogin
	err := s.pool.QueryRow(ctx,
		`SELECT user_code, machine_name, approved_at IS NOT NULL, expires_at FROM cli_logins
		 WHERE user_code=$1 AND expires_at > now() AND consumed_at IS NULL`, userCode).
		Scan(&l.UserCode, &l.MachineName, &l.Approved, &l.ExpiresAt)
	return &l, mapErr(err)
}

// ApproveCLILogin binds a pending login to the approving user.
func (s *Store) ApproveCLILogin(ctx context.Context, userCode, userID string) (*CLILogin, error) {
	var l CLILogin
	err := s.pool.QueryRow(ctx,
		`UPDATE cli_logins SET user_id=$2, approved_at=now()
		 WHERE user_code=$1 AND expires_at > now() AND approved_at IS NULL
		 RETURNING user_code, machine_name, true, expires_at`, userCode, userID).
		Scan(&l.UserCode, &l.MachineName, &l.Approved, &l.ExpiresAt)
	return &l, mapErr(err)
}

// CLIPollStatus is the outcome of a poll.
type CLIPollStatus int

// Poll outcomes.
const (
	CLIPollPending CLIPollStatus = iota
	CLIPollApproved
	CLIPollExpired
)

// PollCLILogin returns the login's state. On the first poll after approval it
// mints an API token, marks the login consumed and returns the token.
func (s *Store) PollCLILogin(ctx context.Context, pollToken string) (status CLIPollStatus, apiToken string, user *User, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var id, machine string
		var userID *string
		var approved, consumed, expired bool
		err := tx.QueryRow(ctx,
			`SELECT id, machine_name, user_id, approved_at IS NOT NULL, consumed_at IS NOT NULL, expires_at <= now()
			 FROM cli_logins WHERE poll_token_hash=$1 FOR UPDATE`, HashToken(pollToken)).
			Scan(&id, &machine, &userID, &approved, &consumed, &expired)
		if err != nil {
			return mapErr(err)
		}
		switch {
		case consumed || expired:
			status = CLIPollExpired
			return nil
		case !approved || userID == nil:
			status = CLIPollPending
			return nil
		}
		apiToken = NewToken("rga_")
		name := "CLI"
		if machine != "" {
			name = "CLI on " + machine
		}
		if _, err := tx.Exec(ctx, `INSERT INTO api_tokens (user_id, name, token_hash) VALUES ($1,$2,$3)`,
			*userID, name, HashToken(apiToken)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE cli_logins SET consumed_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		user, err = scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id=$1`, *userID))
		status = CLIPollApproved
		return err
	})
	return status, apiToken, user, err
}
