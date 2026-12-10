-- The follow-up (see 0023) a run does, once the pull request it waited for
-- is merged. Such a run is not one answer in a thread among others: it
-- neither replaces nor is replaced by another run on the same pull request,
-- so two follow-ups on one pull request both get done, and a question asked
-- there meanwhile does not stop one.
ALTER TABLE runs
    ADD COLUMN follow_up_id uuid REFERENCES follow_ups(id) ON DELETE SET NULL;
