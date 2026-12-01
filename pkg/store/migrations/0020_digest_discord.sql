-- A digest can also be sent in the shape Discord webhooks take.
ALTER TABLE digests DROP CONSTRAINT digests_format_check;
ALTER TABLE digests ADD CONSTRAINT digests_format_check
    CHECK (format IN ('json', 'slack', 'discord'));
