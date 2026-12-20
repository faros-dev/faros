-- The issues and pull requests of tracked repositories, copied from the code
-- provider so they can be filtered across every repository of an
-- organization without asking the provider each time. A sync loop keeps the
-- copy: all open items, and closed ones for a while after they close.

ALTER TABLE repositories
    -- Whether the repository's issues and pull requests are copied.
    ADD COLUMN items_tracked    boolean NOT NULL DEFAULT false,
    -- When a server last took the repository to sync. Keeps two servers apart.
    ADD COLUMN items_claimed_at timestamptz,
    -- When the last sync finished, whether it worked or not.
    ADD COLUMN items_synced_at  timestamptz,
    -- When the open items were last read in full, which finds deleted or
    -- transferred ones.
    ADD COLUMN items_full_at    timestamptz,
    -- Items updated after this were not read yet.
    ADD COLUMN items_cursor     timestamptz,
    -- The provider rate limited the token: no sync before this.
    ADD COLUMN items_retry_at   timestamptz,
    ADD COLUMN items_sync_error text NOT NULL DEFAULT '';

-- Repositories that are reviewed are the ones someone cares about.
UPDATE repositories SET items_tracked = enabled;

CREATE TABLE repository_items (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id              uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    repository_id       uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    kind                text NOT NULL CHECK (kind IN ('issue', 'pull')),
    number              integer NOT NULL,
    title               text NOT NULL,
    html_url            text NOT NULL DEFAULT '',
    state               text NOT NULL CHECK (state IN ('open', 'closed', 'merged')),
    state_reason        text NOT NULL DEFAULT '',
    draft               boolean NOT NULL DEFAULT false,
    author              text NOT NULL DEFAULT '',
    assignees           text[] NOT NULL DEFAULT '{}',
    -- [{"name": "kind/bug", "color": "d73a4a"}]
    labels              jsonb NOT NULL DEFAULT '[]',
    milestone           text NOT NULL DEFAULT '',
    comments            integer NOT NULL DEFAULT 0,
    created_at          timestamptz NOT NULL,
    updated_at          timestamptz NOT NULL,
    closed_at           timestamptz,
    merged_at           timestamptz,
    -- Pull requests only from here on.
    requested_reviewers text[] NOT NULL DEFAULT '{}',
    requested_teams     text[] NOT NULL DEFAULT '{}',
    -- The latest review of each reviewer: [{"login", "state", "submitted_at"}].
    reviews             jsonb NOT NULL DEFAULT '[]',
    -- What the provider says the reviews add up to, under branch protection.
    review_decision     text NOT NULL DEFAULT '',
    -- What the server makes of reviews and labels together; see reviewState.
    review_state        text NOT NULL DEFAULT '',
    -- The combined state of the head commit's checks.
    checks              text NOT NULL DEFAULT '',
    mergeable           text NOT NULL DEFAULT '',
    additions           integer NOT NULL DEFAULT 0,
    deletions           integer NOT NULL DEFAULT 0,
    head_ref            text NOT NULL DEFAULT '',
    base_ref            text NOT NULL DEFAULT '',
    synced_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (repository_id, kind, number)
);
CREATE INDEX repository_items_org ON repository_items (org_id, kind, state, updated_at DESC);
ALTER TABLE repository_items ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON repository_items USING (org_id = (SELECT reagent_current_org()));

-- A filter someone named, to come back to. A view belongs to one person in
-- one organization; the query is the page's URL query string.
CREATE TABLE saved_views (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id     uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    page       text NOT NULL CHECK (page IN ('issues', 'pulls')),
    name       text NOT NULL,
    query      text NOT NULL DEFAULT '',
    pinned     boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX saved_views_user ON saved_views (org_id, user_id, page);
ALTER TABLE saved_views ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON saved_views USING (org_id = (SELECT reagent_current_org()));
