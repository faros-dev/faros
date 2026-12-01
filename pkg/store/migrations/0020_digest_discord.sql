-- A digest can also be sent in the shape Discord webhooks take.
ALTER TABLE digests DROP CONSTRAINT digests_format_check;
ALTER TABLE digests ADD CONSTRAINT digests_format_check
    CHECK (format IN ('json', 'slack', 'discord'));

-- When a digest was last looked at and what came of it ("run queued",
-- "nothing new to say", or the problem), so a look that found nothing is
-- not invisible.
ALTER TABLE digests
    ADD COLUMN looked_at timestamptz,
    ADD COLUMN last_outcome text NOT NULL DEFAULT '';
