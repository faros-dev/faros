-- Logins compare without case from here on, as GitHub's do. The server
-- already matched its admin users that way, so two accounts whose logins
-- differed only in case could both pass as one admin user. Any such pair gets
-- a suffix on the later account, then the index keeps it from recurring.
WITH ranked AS (
    SELECT id, row_number() OVER (PARTITION BY lower(login) ORDER BY created_at, id) AS n FROM users
)
UPDATE users u SET login = u.login || '-' || ranked.n FROM ranked WHERE ranked.id = u.id AND ranked.n > 1;
CREATE UNIQUE INDEX users_login_lower ON users (lower(login));

-- The name the provider knows the account by, kept up to date at each
-- sign-in. It differs from users.login when that name was taken here by
-- someone else, and it is what a provider-qualified admin user
-- ("github:alice") is matched against. Existing rows start from the instance
-- login, which is the provider's name for everyone who did not get a suffix.
ALTER TABLE identities ADD COLUMN login text NOT NULL DEFAULT '';
UPDATE identities i SET login = u.login FROM users u WHERE u.id = i.user_id;
