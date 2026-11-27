-- Two more ways a run comes about. A follow-up can be asked for on the pull
-- request's conversation, by a comment that mentions the reviewer, and is
-- then answered there; thread_comment_id is then the comment that asked. And
-- an iteration is work on a pull request the reviewer itself opened (see
-- 0012).
ALTER TABLE runs
    ADD COLUMN conversation boolean NOT NULL DEFAULT false,
    -- Who asked for the run in a comment, as "@login". Empty when nobody did.
    ADD COLUMN asked_by text NOT NULL DEFAULT '';

ALTER TABLE runs DROP CONSTRAINT runs_kind_check;
ALTER TABLE runs ADD CONSTRAINT runs_kind_check
    CHECK (kind IN ('review', 'follow_up', 'iteration'));
