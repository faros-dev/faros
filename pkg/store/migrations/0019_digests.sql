-- A digest tells a person what needs them in the repositories they follow: a
-- pull request or issue opened, a reply to them, a review asked of them,
-- something of theirs that stalled. On a schedule the server reads what
-- happened since the digest's cursor, the harness phrases it from the
-- person's prompt, and the message goes to a webhook. See DESIGN.md, Digests.
CREATE TABLE digests (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id               uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    -- The connection whose token reads the repositories; usually a GitHub
    -- user, whose personal access token sees what the person sees.
    connection_id        uuid NOT NULL REFERENCES code_provider_connections(id) ON DELETE CASCADE,
    name                 text NOT NULL,
    -- The GitHub login the digest is about.
    login                text NOT NULL,
    -- [{"full_name": "owner/name", "prs": bool, "issues": bool,
    -- "unreviewed": bool}]. What involves the login is always told; the
    -- switches add everything opened and every pull request nobody reviewed.
    repositories         jsonb NOT NULL DEFAULT '[]',
    -- The person's own instructions for the harness.
    prompt               text NOT NULL DEFAULT '',
    -- Either an interval, or times of day ("HH:MM") on weekdays (0 Sunday to
    -- 6 Saturday) in a time zone.
    interval_seconds     integer NOT NULL DEFAULT 0,
    times                text[] NOT NULL DEFAULT '{}',
    weekdays             integer[] NOT NULL DEFAULT '{1,2,3,4,5}',
    time_zone            text NOT NULL DEFAULT 'UTC',
    -- A pull request nobody reviewed for this long is stale. A state that
    -- still holds is said again every remind_every_seconds.
    stale_after_seconds  integer NOT NULL DEFAULT 345600,
    remind_every_seconds integer NOT NULL DEFAULT 86400,
    -- Where the message goes. Empty means it is only shown here.
    webhook_url          text NOT NULL DEFAULT '',
    enc_webhook_secret   bytea,
    format               text NOT NULL DEFAULT 'json' CHECK (format IN ('json', 'slack')),
    enabled              boolean NOT NULL DEFAULT true,
    -- Everything that happened before this was read already. It moves only
    -- when a digest was sent or there was nothing to say.
    cursor_at            timestamptz NOT NULL DEFAULT now(),
    next_due_at          timestamptz,
    -- When the schedule last looked at it; doubles as the claim that keeps
    -- replicas from taking the same digest.
    checked_at           timestamptz,
    last_run_id          uuid,
    last_sent_at         timestamptz,
    -- Why the last look failed; empty when it worked.
    last_error           text NOT NULL DEFAULT '',
    created_by           uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);
CREATE INDEX digests_due ON digests(next_due_at) WHERE enabled;

ALTER TABLE digests ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON digests USING (org_id = (SELECT reagent_current_org()));

-- What a digest has said and remembers. A thing that happened is told once:
-- its row, with last_sent_at, is what keeps it from being told again. A
-- state (waiting, stale) is told again every remind_every_seconds. Rows of
-- kind 'memory' are not events but what the server knows about a pull
-- request between looks: its head, whether anyone reviewed it, whether the
-- login took part.
CREATE TABLE digest_items (
    digest_id     uuid NOT NULL REFERENCES digests(id) ON DELETE CASCADE,
    org_id        uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    key           text NOT NULL,
    kind          text NOT NULL,
    repository    text NOT NULL,
    number        integer NOT NULL,
    title         text NOT NULL DEFAULT '',
    url           text NOT NULL DEFAULT '',
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    last_sent_at  timestamptz,
    -- What the digest last said about it.
    text          text NOT NULL DEFAULT '',
    state         jsonb NOT NULL DEFAULT '{}',
    PRIMARY KEY (digest_id, key)
);
CREATE INDEX digest_items_target ON digest_items(digest_id, repository, number);

ALTER TABLE digest_items ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON digest_items USING (org_id = (SELECT reagent_current_org()));

-- A digest is a run: queued, dispatched and logged like a review, with no
-- repository and no checkout. The events it was given and the cursor it read
-- up to are kept on the run, so the answer can be checked against them and
-- the cursor moved when the message was sent.
ALTER TABLE runs ALTER COLUMN repository_id DROP NOT NULL;
ALTER TABLE runs
    ADD COLUMN digest_id uuid REFERENCES digests(id) ON DELETE CASCADE,
    ADD COLUMN digest_events jsonb,
    -- What the look learned about each pull request (its head, whether it
    -- was reviewed), applied to digest_items only once the message was
    -- sent, so a failed run tells about the same push or failed check again.
    ADD COLUMN digest_memory jsonb,
    ADD COLUMN digest_cursor timestamptz;
ALTER TABLE runs DROP CONSTRAINT runs_kind_check;
ALTER TABLE runs ADD CONSTRAINT runs_kind_check
    CHECK (kind IN ('review', 'follow_up', 'iteration', 'digest'));
ALTER TABLE runs ADD CONSTRAINT runs_target_check
    CHECK ((kind = 'digest') = (digest_id IS NOT NULL) AND (kind = 'digest') = (repository_id IS NULL));
CREATE INDEX runs_digest ON runs(digest_id, created_at DESC) WHERE digest_id IS NOT NULL;

ALTER TABLE digests ADD CONSTRAINT digests_last_run_fkey
    FOREIGN KEY (last_run_id) REFERENCES runs(id) ON DELETE SET NULL;

-- Every attempt to deliver a digest's message to its webhook.
CREATE TABLE digest_deliveries (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    digest_id   uuid NOT NULL REFERENCES digests(id) ON DELETE CASCADE,
    org_id      uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    run_id      uuid REFERENCES runs(id) ON DELETE SET NULL,
    attempt     integer NOT NULL,
    status_code integer NOT NULL DEFAULT 0,
    -- The start of what the webhook answered, and why the attempt failed
    -- when it did not answer at all.
    response    text NOT NULL DEFAULT '',
    error       text NOT NULL DEFAULT '',
    sent_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX digest_deliveries_digest ON digest_deliveries(digest_id, sent_at DESC);

ALTER TABLE digest_deliveries ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON digest_deliveries USING (org_id = (SELECT reagent_current_org()));

-- A digest's run is started by its schedule.
ALTER TABLE runs DROP CONSTRAINT runs_trigger_check;
ALTER TABLE runs ADD CONSTRAINT runs_trigger_check
    CHECK (trigger IN ('webhook', 'manual', 'retry', 'comment', 'schedule'));
