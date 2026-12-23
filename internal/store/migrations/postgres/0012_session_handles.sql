-- Session handles (terminal.md, "Session handles"; data-model.md, "Migrations"): every session gets a short,
-- readable, unique name. Existing sessions get the default form <prefix>-<role>-<n>, where the prefix is the
-- project's slug, or the machine's name for a session with no project, as a handle word (lowercase; each run of other
-- characters one hyphen; hyphens trimmed from both ends; 'session' when nothing is left), and n numbers the sessions
-- of each prefix and role by created_at, then lane_id. A prefix too long for the 64 characters is cut, and a hyphen it
-- then ends in trimmed. A row whose cut handle an earlier row took (two long prefixes that share their first
-- characters) takes the lane's last six characters in lowercase as its n. Handles are validated in Go.
-- handle_set_at is when the handle was last set (the row's creation, then each rename, always increasing): the
-- requested_at of the session's tmux_renames item, so labd applies each rename once and the newest one wins.
ALTER TABLE sessions ADD COLUMN handle TEXT;
ALTER TABLE sessions ADD COLUMN handle_set_at BIGINT;

CREATE TEMPORARY TABLE handle_backfill ON COMMIT DROP AS
WITH words AS (
  SELECT s.lane_id, s.role, s.created_at,
         coalesce(nullif(btrim(regexp_replace(lower(coalesce(p.slug, m.name)), '[^a-z0-9]+', '-', 'g'), '-'), ''),
                  'session') AS prefix
  FROM sessions s
  JOIN machines m ON m.id = s.machine_id
  LEFT JOIN projects p ON p.id = s.project_id
), numbered AS (
  SELECT lane_id, role, prefix, created_at,
         row_number() OVER (PARTITION BY prefix, role ORDER BY created_at, lane_id) AS n
  FROM words
), named AS (
  SELECT lane_id, role, prefix, n, created_at,
         rtrim(left(prefix, 64 - length(role) - 2 - length(n::text)), '-') || '-' || role || '-' || n AS handle
  FROM numbered
)
SELECT lane_id, role, prefix, n, handle,
       row_number() OVER (PARTITION BY handle ORDER BY created_at, lane_id) AS taken
FROM named;

UPDATE sessions s
SET handle_set_at = s.created_at,
    handle = CASE WHEN b.taken = 1 THEN b.handle
                  ELSE rtrim(left(b.prefix, 64 - length(b.role) - 2 - 6), '-') || '-' || b.role || '-' ||
                       lower(right(s.lane_id, 6))
             END
FROM handle_backfill b
WHERE b.lane_id = s.lane_id;

ALTER TABLE sessions ALTER COLUMN handle SET NOT NULL;
ALTER TABLE sessions ALTER COLUMN handle_set_at SET NOT NULL;
CREATE UNIQUE INDEX sessions_handle ON sessions (handle);

-- The counter of each <prefix>-<role>: the last n a default handle took. The key is the whole prefix, even when a
-- handle had to cut it.
CREATE TABLE handle_counters (
  prefix TEXT   PRIMARY KEY,
  last_n BIGINT NOT NULL
);
INSERT INTO handle_counters (prefix, last_n)
SELECT prefix || '-' || role, max(n) FROM handle_backfill GROUP BY prefix, role;
