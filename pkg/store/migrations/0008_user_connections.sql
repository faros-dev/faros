-- A connection can also be a GitHub user instead of a GitHub App (kind
-- 'github_user'): the personal access token of an ordinary account, often a
-- machine user. It reviews pull requests in repositories where nobody can or
-- will install an app. Nothing is installed, so GitHub sends no webhooks and
-- lists no repositories: repositories are added by hand and polled.
ALTER TABLE code_provider_connections
    ADD COLUMN enc_token bytea,
    -- GitHub logins whose review commands are acted on. With an app, write
    -- access to the repository decides that; here the repository belongs to
    -- someone else, so the people are named.
    ADD COLUMN trigger_logins text[] NOT NULL DEFAULT '{}',
    -- How often each repository of the connection is polled, as chosen by its
    -- owner. Every poll is a request against the rate limit of the token.
    ADD COLUMN poll_interval_seconds integer NOT NULL DEFAULT 60,
    -- Set when GitHub rate limited the token: the longer interval the server
    -- slowed down to by itself. 0 when it never had to. The interval in force
    -- is the larger of the two.
    ADD COLUMN poll_backoff_seconds integer NOT NULL DEFAULT 0,
    -- When GitHub last rate limited the token.
    ADD COLUMN poll_limited_at timestamptz,
    -- GitHub said when the limit lifts; nothing is polled before then.
    ADD COLUMN poll_paused_until timestamptz;

-- Polling state of a repository added by hand.
ALTER TABLE repositories
    -- Comments updated before this were already read.
    ADD COLUMN poll_cursor timestamptz,
    -- ETag of the last answer, so an unchanged repository costs no rate limit.
    ADD COLUMN poll_etag text NOT NULL DEFAULT '',
    ADD COLUMN polled_at timestamptz,
    -- Why the last poll failed; empty when it worked.
    ADD COLUMN poll_error text NOT NULL DEFAULT '';
