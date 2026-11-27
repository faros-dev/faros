-- What a runner checks in a pull request before the review (go, python, ...),
-- chosen per runner in the UI. Empty means the review only reads the code.
ALTER TABLE runners ADD COLUMN checks text[] NOT NULL DEFAULT '{}';
