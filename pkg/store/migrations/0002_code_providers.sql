-- One configured integration with a code provider. On GitHub: a GitHub App.
-- org_id is NULL for the connection shared by the whole instance.
CREATE TABLE code_provider_connections (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id             uuid REFERENCES orgs(id) ON DELETE CASCADE,
    kind               text NOT NULL,
    name               text NOT NULL,
    base_url           text NOT NULL,
    api_url            text NOT NULL,
    -- The provider's ID for the integration. GitHub: the app ID.
    external_id        text NOT NULL,
    slug               text NOT NULL DEFAULT '',
    owner_login        text NOT NULL DEFAULT '',
    html_url           text NOT NULL DEFAULT '',
    client_id          text NOT NULL DEFAULT '',
    enc_client_secret  bytea,
    enc_private_key    bytea,
    enc_webhook_secret bytea,
    webhooks_active    boolean NOT NULL DEFAULT false,
    created_by         uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, base_url, external_id)
);
-- At most one instance-wide connection per provider kind.
CREATE UNIQUE INDEX code_provider_connections_instance ON code_provider_connections(kind) WHERE org_id IS NULL;
CREATE INDEX code_provider_connections_org ON code_provider_connections(org_id);

-- Short-lived state for flows that leave for the provider and come back:
-- creating an app from a manifest, and installing it on an account.
CREATE TABLE connection_setups (
    state_hash    text PRIMARY KEY,
    purpose       text NOT NULL CHECK (purpose IN ('manifest', 'install')),
    org_id        uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    connection_id uuid REFERENCES code_provider_connections(id) ON DELETE CASCADE,
    instance_wide boolean NOT NULL DEFAULT false,
    base_url      text NOT NULL DEFAULT '',
    api_url       text NOT NULL DEFAULT '',
    expires_at    timestamptz NOT NULL
);

-- A connection granted access to one account at the provider. Belongs to
-- exactly one org here.
CREATE TABLE installations (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id      uuid NOT NULL REFERENCES code_provider_connections(id) ON DELETE CASCADE,
    org_id             uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    external_id        text NOT NULL,
    account_name       text NOT NULL DEFAULT '',
    account_type       text NOT NULL DEFAULT '',
    account_avatar_url text NOT NULL DEFAULT '',
    html_url           text NOT NULL DEFAULT '',
    all_repositories   boolean NOT NULL DEFAULT false,
    suspended          boolean NOT NULL DEFAULT false,
    created_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (connection_id, external_id)
);
CREATE INDEX installations_org ON installations(org_id);

CREATE TABLE repositories (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id          uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    installation_id uuid NOT NULL REFERENCES installations(id) ON DELETE CASCADE,
    external_id     text NOT NULL,
    full_name       text NOT NULL,
    default_branch  text NOT NULL DEFAULT '',
    private         boolean NOT NULL DEFAULT false,
    html_url        text NOT NULL DEFAULT '',
    enabled         boolean NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (installation_id, external_id)
);
CREATE INDEX repositories_org ON repositories(org_id);

-- A record of each webhook received, for deduplication and for showing users
-- what arrived. org_id is NULL when the delivery could not be tied to an org.
CREATE TABLE webhook_deliveries (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id            uuid NOT NULL REFERENCES code_provider_connections(id) ON DELETE CASCADE,
    delivery_id              text NOT NULL,
    org_id                   uuid REFERENCES orgs(id) ON DELETE CASCADE,
    event                    text NOT NULL,
    action                   text NOT NULL DEFAULT '',
    repository               text NOT NULL DEFAULT '',
    status                   text NOT NULL CHECK (status IN ('processed', 'ignored', 'failed')),
    detail                   text NOT NULL DEFAULT '',
    received_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (connection_id, delivery_id)
);
CREATE INDEX webhook_deliveries_org ON webhook_deliveries(org_id, received_at DESC);
