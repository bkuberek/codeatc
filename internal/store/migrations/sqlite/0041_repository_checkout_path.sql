-- A repository's checkout path on every machine that has none of its own (data-model.md, "Checkout paths"):
-- home-relative (~/...) or absolute, NULL for the default.
ALTER TABLE repositories ADD COLUMN checkout_path TEXT CHECK (checkout_path LIKE '~/%' OR checkout_path LIKE '/%');

-- A machine's home directory, the last one a report named: a report whose disk part did not finish names none, and
-- the home stays. Filled from each machine's checkpointed report.
ALTER TABLE machines ADD COLUMN home TEXT;
UPDATE machines SET home = (
  SELECT json_extract(v.value, '$.path')
  FROM json_each(CASE WHEN json_valid(machines.last_report) THEN machines.last_report ELSE '{}' END, '$.machine.volumes') v
  WHERE json_type(v.value) = 'object'
    AND EXISTS (SELECT 1 FROM json_each(v.value, '$.roles') r WHERE r.value = 'home')
    AND substr(json_extract(v.value, '$.path'), 1, 1) = '/'
  LIMIT 1);

-- No machine switches paths silently. Before this release a machine without a row took
-- <home>/development/<owner>/<repo> from the repository URL; from it, such a machine follows the coordinator's
-- layout. So every pair of a machine and a repository that was used, and has no row, gets one with the path it
-- resolves to today: a launch item, a session's working directory or a projects volume of the machine's report
-- shows a directory, and the directory is that path for one of the repositories (of the session's project, when it
-- names one). A pair never used follows the new layout.
INSERT OR IGNORE INTO repository_checkouts (repository_id, machine_id, path)
WITH homes AS (
  SELECT m.id AS machine_id, rtrim(m.home, '/') AS home
  FROM machines m WHERE m.revoked_at IS NULL AND substr(m.home, 1, 1) = '/' AND rtrim(m.home, '/') <> ''
),
dirs AS (
  SELECT s.machine_id, s.project_id, json_extract(s.launch_spec, '$.project.checkout_path') AS dir
    FROM sessions s WHERE json_valid(s.launch_spec) AND json_type(s.launch_spec, '$.project') = 'object'
  UNION
  SELECT s.machine_id, s.project_id, s.cwd FROM sessions s WHERE s.cwd IS NOT NULL
  UNION
  SELECT m.id, NULL, json_extract(v.value, '$.path')
  FROM machines m,
    json_each(CASE WHEN json_valid(m.last_report) THEN m.last_report ELSE '{}' END, '$.machine.volumes') v
  WHERE json_type(v.value) = 'object' AND EXISTS (SELECT 1 FROM json_each(v.value, '$.roles') r WHERE r.value = 'projects')
),
rests AS (
  -- The part of each directory below <home>/development/.
  SELECT d.machine_id, d.project_id, h.home, substr(d.dir, length(h.home) + 14) AS rest
  FROM dirs d JOIN homes h ON h.machine_id = d.machine_id
  WHERE typeof(d.dir) = 'text' AND substr(d.dir, 1, length(h.home) + 13) = h.home || '/development/'
),
firsts AS (
  SELECT machine_id, project_id, home,
    substr(rest, 1, instr(rest, '/') - 1) AS owner_part, substr(rest, instr(rest, '/') + 1) AS after
  FROM rests WHERE instr(rest, '/') > 1
),
below AS (
  SELECT machine_id, project_id, home, owner_part,
    CASE WHEN instr(after, '/') > 0 THEN substr(after, 1, instr(after, '/') - 1) ELSE after END AS repo_part
  FROM firsts
),
trimmed AS (
  SELECT r.id, r.project_id, rtrim(trim(r.repo_url), '/') AS u FROM repositories r
),
urls AS (
  SELECT id, project_id, rtrim(CASE WHEN substr(u, -4) = '.git' THEN substr(u, 1, length(u) - 4) ELSE u END, '/') AS url
  FROM trimmed
)
SELECT DISTINCT u.id, b.machine_id, b.home || '/development/' || b.owner_part || '/' || b.repo_part
FROM below b JOIN urls u ON (b.project_id IS NULL OR b.project_id = u.project_id)
WHERE b.owner_part <> '' AND b.repo_part <> ''
  AND substr(u.url, -(length(b.owner_part) + length(b.repo_part) + 2)) IN
    ('/' || b.owner_part || '/' || b.repo_part, ':' || b.owner_part || '/' || b.repo_part)
  AND NOT EXISTS (SELECT 1 FROM repository_checkouts c WHERE c.repository_id = u.id AND c.machine_id = b.machine_id);
