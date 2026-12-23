-- A project's launch rate limit (coordinators.md, "Limits"): how many workers its coordinators may launch in an
-- hour, 0 for no limit. Every project keeps the 12 the console enforced before this migration.
ALTER TABLE projects ADD COLUMN launches_per_hour INTEGER NOT NULL DEFAULT 12 CHECK (launches_per_hour >= 0);
