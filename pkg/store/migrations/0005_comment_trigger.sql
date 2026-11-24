-- Runs can be started by a "/review" comment on the pull request.
ALTER TABLE runs DROP CONSTRAINT runs_trigger_check;
ALTER TABLE runs ADD CONSTRAINT runs_trigger_check
    CHECK (trigger IN ('webhook', 'manual', 'retry', 'comment'));
