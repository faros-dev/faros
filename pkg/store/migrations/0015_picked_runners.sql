-- A review started by hand can be limited to runners picked for it. The names
-- are kept as they were then, to say which runners the run is waiting for.
ALTER TABLE runs ADD COLUMN picked_runner_ids uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE runs ADD COLUMN picked_runner_names text[] NOT NULL DEFAULT '{}';
