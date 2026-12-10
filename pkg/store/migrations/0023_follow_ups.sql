-- A follow-up that waits for a merge. Asked on a pull request to do
-- something once it is merged ("once this merges, open a follow-up PR that
-- ..."), the reviewer records what is to be done and does it when the pull
-- request is merged: a run on the base branch makes the change and opens a
-- pull request from it, which the reviewer then looks after (see 0012).
CREATE TABLE follow_ups (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id            uuid NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    repository_id     uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    -- The pull request it was asked on, whose merge it waits for.
    pr_number         integer NOT NULL,
    pr_title          text NOT NULL DEFAULT '',
    pr_url            text NOT NULL DEFAULT '',
    -- Who asked, as "@login", and what is to be done, in the reviewer's own
    -- words from when it was asked.
    asked_by          text NOT NULL DEFAULT '',
    task              text NOT NULL,
    -- Where it was asked, so that the answer goes there; as on runs.
    thread_comment_id bigint NOT NULL DEFAULT 0,
    conversation      boolean NOT NULL DEFAULT false,
    -- waiting: for the merge. working: a run is making the change. done:
    -- a pull request was opened (owned_pr_id), or the run found nothing left
    -- to do. failed: the run did not finish; state_detail says why. dropped:
    -- the pull request was closed without being merged, or a person dropped
    -- it.
    state             text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'working', 'done', 'failed', 'dropped')),
    state_detail      text NOT NULL DEFAULT '',
    -- The follow-up that recorded it, the run that does it, and the pull
    -- request that run opened.
    asked_run_id      uuid REFERENCES runs(id) ON DELETE SET NULL,
    run_id            uuid REFERENCES runs(id) ON DELETE SET NULL,
    owned_pr_id       uuid REFERENCES owned_pull_requests(id) ON DELETE SET NULL,
    -- When the pull request was last looked at; doubles as the claim that
    -- keeps replicas from looking at the same one.
    checked_at        timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX follow_ups_due ON follow_ups(checked_at) WHERE state IN ('waiting', 'working');
CREATE INDEX follow_ups_run ON follow_ups(run_id);

ALTER TABLE follow_ups ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON follow_ups USING (org_id = (SELECT reagent_current_org()));
