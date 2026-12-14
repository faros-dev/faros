-- A follow-up can be added by hand on a pull request that was closed without
-- being merged. There is no merge to wait for: it is taken up at once, on
-- the base branch, with the closed pull request's commits at hand. Without
-- this mark, a follow-up whose pull request is closed without a merge is
-- dropped, as the merge it waited for will not come.
ALTER TABLE follow_ups
    ADD COLUMN unmerged boolean NOT NULL DEFAULT false;
