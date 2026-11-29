-- Whether pull requests are reviewed on their own when opened or updated, or
-- only when someone asks. On by default: that is what reviews being on meant
-- until now. Only a GitHub App hears about pull requests, so the column means
-- nothing for a repository added by hand.
ALTER TABLE repositories ADD COLUMN auto_review boolean NOT NULL DEFAULT true;
