-- The message a digest run wrote, line by line with what each line is about,
-- so it can be shown grouped by repository with links: {"lines": [{"key",
-- "kind", "repository", "number", "issue", "title", "url", "text",
-- "repeat"}], "note": "..."}. summary keeps the same message as plain text.
ALTER TABLE runs ADD COLUMN digest_message jsonb;
