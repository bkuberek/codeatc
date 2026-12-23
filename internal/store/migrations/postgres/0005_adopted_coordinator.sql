-- A project's coordinator may be a session the owner adopted (coordinators.md, "Coordinator sessions"): an existing
-- session made the coordinator, which the console never launched and never restarts. False for a coordinator the
-- console launched, and so for every project that had one before this migration.
ALTER TABLE projects ADD COLUMN coordinator_adopted BOOLEAN NOT NULL DEFAULT false;
