-- A review can also be asked for by putting a label on a pull request, in
-- repositories that are polled (connections of kind 'github_user').
ALTER TABLE code_provider_connections
    -- Labels that ask for a review when one of trigger_logins applies them.
    -- Empty means labels are not looked at.
    ADD COLUMN trigger_labels text[] NOT NULL DEFAULT '{}';

-- Labelling is read from the repository's issue events, a list of its own
-- with its own place to go on from: it is only read while labels are set.
ALTER TABLE repositories
    -- Events before this are not acted on.
    ADD COLUMN poll_event_cursor timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN poll_event_etag text NOT NULL DEFAULT '';

ALTER TABLE runs DROP CONSTRAINT runs_trigger_check;
ALTER TABLE runs ADD CONSTRAINT runs_trigger_check
    CHECK (trigger IN ('webhook', 'manual', 'retry', 'comment', 'schedule', 'label'));
