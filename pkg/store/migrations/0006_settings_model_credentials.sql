-- How long a review may wait for a runner before it is given up.
ALTER TABLE orgs ADD COLUMN queue_timeout_seconds integer NOT NULL DEFAULT 86400;

-- A model endpoint and its secret, supplied by an org for its runners to use.
-- The secret is stored sealed and is never returned by the API.
CREATE TABLE model_credentials (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id       uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    name         text NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('anthropic')),
    base_url     text NOT NULL DEFAULT '',
    auth_scheme  text NOT NULL CHECK (auth_scheme IN ('api_key', 'bearer')),
    model        text NOT NULL DEFAULT '',
    enc_secret   bytea NOT NULL,
    -- Last characters of the secret, to tell credentials apart.
    secret_hint  text NOT NULL DEFAULT '',
    is_default   boolean NOT NULL DEFAULT false,
    created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    UNIQUE (org_id, name)
);
-- At most one default per org.
CREATE UNIQUE INDEX model_credentials_default ON model_credentials(org_id) WHERE is_default;

ALTER TABLE rules ADD COLUMN model_credential_id uuid REFERENCES model_credentials(id) ON DELETE SET NULL;

-- The name is kept beside the reference so a run can still say which
-- credential it was queued with after that credential is deleted.
ALTER TABLE runs
    ADD COLUMN model_credential_id uuid REFERENCES model_credentials(id) ON DELETE SET NULL,
    ADD COLUMN model_credential_name text NOT NULL DEFAULT '';
