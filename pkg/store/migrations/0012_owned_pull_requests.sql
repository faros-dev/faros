-- Pull requests the reviewer opened because someone asked it to. It keeps
-- working on each until the checks on its head pass and its own review finds
-- nothing to fix, or until it gives up.
CREATE TABLE owned_pull_requests (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id           uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    repository_id    uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    number           integer NOT NULL,
    title            text NOT NULL DEFAULT '',
    url              text NOT NULL DEFAULT '',
    -- The branch the reviewer pushes to, and the one it is to be merged into.
    branch           text NOT NULL,
    base_ref         text NOT NULL,
    head_sha         text NOT NULL,
    -- The pull request it was asked for on, and who asked ("@login").
    source_pr_number integer NOT NULL,
    requested_by     text NOT NULL DEFAULT '',
    -- 'released' is a person telling the reviewer to stop looking after it.
    state            text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'merged', 'closed', 'released')),
    -- working: a run is writing the next commit. checking: pushed, waiting
    -- for checks and review. ready: nothing left to fix. stopped: gave up.
    phase            text NOT NULL DEFAULT 'checking' CHECK (phase IN ('working', 'checking', 'ready', 'stopped')),
    phase_detail     text NOT NULL DEFAULT '',
    -- Iterations made without a person asking, since one last did.
    attempts         integer NOT NULL DEFAULT 0,
    max_attempts     integer NOT NULL DEFAULT 5,
    -- When a person last said something there that no iteration has taken
    -- up yet, and the time from which comments are still to be read.
    feedback_at      timestamptz,
    feedback_since   timestamptz NOT NULL DEFAULT now(),
    pushed_at        timestamptz NOT NULL DEFAULT now(),
    -- When its state at the provider was last looked at; doubles as the
    -- claim that keeps replicas from looking at the same one.
    checked_at       timestamptz,
    last_run_id      uuid REFERENCES runs(id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (repository_id, number)
);
CREATE INDEX owned_pull_requests_open ON owned_pull_requests(checked_at) WHERE state = 'open';

ALTER TABLE owned_pull_requests ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON owned_pull_requests USING (org_id = (SELECT reagent_current_org()));

-- The pull request a run opened or worked on.
ALTER TABLE runs
    ADD COLUMN owned_pr_id uuid REFERENCES owned_pull_requests(id) ON DELETE SET NULL;
