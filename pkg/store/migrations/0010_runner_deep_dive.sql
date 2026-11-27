-- One switch per runner replaces the per-language checks: with deep dive on,
-- the reviewer may build the pull request and run its tests in a sandbox on
-- the runner's machine.
ALTER TABLE runners DROP COLUMN checks;
ALTER TABLE runners ADD COLUMN deep_dive boolean NOT NULL DEFAULT false;
