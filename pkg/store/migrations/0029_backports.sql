-- A backport is a follow-up that brings a merged pull request's change to
-- another branch: the run checks that branch out, the runner cherry-picks
-- the change in, and the pull request it opens targets that branch.
-- backport_to is the branch; empty for a follow-up or a run that is not a
-- backport. pr_head_sha is the pull request's own last commit, which the
-- runner reads the change from when the pull request was not merged with a
-- merge commit (base_sha is then the squash or rebase commit).
ALTER TABLE follow_ups ADD COLUMN backport_to text NOT NULL DEFAULT '';
ALTER TABLE runs
    ADD COLUMN backport_to text NOT NULL DEFAULT '',
    ADD COLUMN pr_head_sha text NOT NULL DEFAULT '';
