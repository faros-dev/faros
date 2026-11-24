CREATE TABLE users (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    login          text NOT NULL UNIQUE,
    name           text NOT NULL DEFAULT '',
    email          text NOT NULL DEFAULT '',
    avatar_url     text NOT NULL DEFAULT '',
    instance_admin boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now()
);

-- How a user proves who they are. One row per sign-in provider, so a user is
-- not tied to any single code provider.
CREATE TABLE identities (
    provider   text NOT NULL,
    subject    text NOT NULL,
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, subject)
);
CREATE INDEX identities_user_id ON identities(user_id);

CREATE TABLE sessions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash   text NOT NULL UNIQUE,
    user_agent   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);

CREATE TABLE api_tokens (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         text NOT NULL,
    token_hash   text NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);

CREATE TABLE cli_logins (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_code       text NOT NULL UNIQUE,
    poll_token_hash text NOT NULL UNIQUE,
    machine_name    text NOT NULL DEFAULT '',
    user_id         uuid REFERENCES users(id) ON DELETE CASCADE,
    approved_at     timestamptz,
    consumed_at     timestamptz,
    expires_at      timestamptz NOT NULL
);

CREATE TABLE orgs (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug                text NOT NULL UNIQUE,
    name                text NOT NULL,
    personal            boolean NOT NULL DEFAULT false,
    max_concurrent_runs integer NOT NULL DEFAULT 2,
    created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
    org_id     uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       text NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, user_id)
);
CREATE INDEX memberships_user_id ON memberships(user_id);

CREATE TABLE runners (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id                  uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    name                    text NOT NULL,
    labels                  text[] NOT NULL DEFAULT '{}',
    max_parallel            integer NOT NULL DEFAULT 1 CHECK (max_parallel >= 1),
    registration_token_hash text UNIQUE,
    registration_expires_at timestamptz,
    credential_hash         text UNIQUE,
    registered_at           timestamptz,
    hostname                text NOT NULL DEFAULT '',
    harnesses               text[] NOT NULL DEFAULT '{}',
    version                 text NOT NULL DEFAULT '',
    connected               boolean NOT NULL DEFAULT false,
    last_seen_at            timestamptz,
    created_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);
