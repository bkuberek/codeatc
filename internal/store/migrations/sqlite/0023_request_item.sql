-- Release G1 (owner-requests.md, "A request"; work.md, "Owner requests on an item"): Postgres's 0023 in SQLite.
-- ALTER TABLE ADD COLUMN with no default rewrites no row.

ALTER TABLE owner_requests ADD COLUMN item TEXT;
