-- Whether a follow-up that waits for a merge is tracked as an issue in the
-- repository, opened by the reviewer when the follow-up is recorded and closed
-- when it is over. Off by default: an issue is opened in the repository
-- itself, where its maintainers may not want one from a bot.
ALTER TABLE repositories ADD COLUMN follow_up_issues boolean NOT NULL DEFAULT false;

-- The issue that tracks a follow-up, when the repository wants one.
-- issue_number is 0 while there is none. issue_note says why there is none,
-- or is 'opening' while one is being opened, which keeps two servers from
-- opening two; issue_claimed_at is when, so that a claim whose server died
-- expires. issue_seen_comment is the last comment on the issue that was read
-- for additions to the task.
ALTER TABLE follow_ups
    ADD COLUMN issue_number       integer NOT NULL DEFAULT 0,
    ADD COLUMN issue_url          text NOT NULL DEFAULT '',
    ADD COLUMN issue_note         text NOT NULL DEFAULT '',
    ADD COLUMN issue_claimed_at   timestamptz,
    ADD COLUMN issue_seen_comment bigint NOT NULL DEFAULT 0;
