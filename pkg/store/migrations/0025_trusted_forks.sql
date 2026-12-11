-- GitHub accounts whose pull requests from forks are reviewed automatically,
-- as pull requests from the repository itself are. Code from a fork runs on
-- the organization's runners, so by default it only runs when a member asks.
-- Each entry is {"login": ..., "id": ...}: the login as typed, and the
-- account's number, which is what is matched, since logins can be renamed and
-- taken by someone else.
ALTER TABLE orgs ADD COLUMN trusted_fork_authors jsonb NOT NULL DEFAULT '[]';
