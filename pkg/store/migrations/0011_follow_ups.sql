-- A run is a review, or a follow-up: the reviewer's answer to a reply in the
-- thread of one of its comments. A follow-up goes through the same queue and
-- runners as a review. Its answer is kept in summary and the link to it in
-- review_url.
ALTER TABLE runs
    ADD COLUMN kind text NOT NULL DEFAULT 'review' CHECK (kind IN ('review', 'follow_up')),
    -- The provider's ID of the comment that started the thread, which is the
    -- one an answer is posted under. 0 for a review.
    ADD COLUMN thread_comment_id bigint NOT NULL DEFAULT 0,
    -- The provider's ID of the reply being answered. 0 for a review.
    ADD COLUMN reply_comment_id bigint NOT NULL DEFAULT 0;

-- Replies are written on lines of the diff, and a repository added by hand
-- has those polled next to its conversation comments. Each list has its own
-- ETag; the cursor is shared.
ALTER TABLE repositories
    ADD COLUMN poll_review_etag text NOT NULL DEFAULT '';
