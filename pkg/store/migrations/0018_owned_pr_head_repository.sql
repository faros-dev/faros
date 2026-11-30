-- A pull request of the reviewer's own can come from a fork: a GitHub user
-- that may not push to a repository pushes to its own fork of it instead.
-- "owner/name" of that fork, or empty when the branch is in the repository.
ALTER TABLE owned_pull_requests ADD COLUMN head_repository text NOT NULL DEFAULT '';
