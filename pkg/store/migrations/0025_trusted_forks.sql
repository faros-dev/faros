-- GitHub logins whose pull requests from forks are reviewed automatically,
-- as pull requests from the repository itself are. Code from a fork runs on
-- the organization's runners, so by default it only runs when a member asks.
ALTER TABLE orgs ADD COLUMN trusted_fork_logins text[] NOT NULL DEFAULT '{}';
