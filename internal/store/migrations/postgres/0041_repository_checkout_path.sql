-- A repository's checkout path on every machine that has none of its own (data-model.md, "Checkout paths"):
-- home-relative (~/...) or absolute, NULL for the default.
ALTER TABLE repositories ADD COLUMN checkout_path TEXT CHECK (checkout_path LIKE '~/%' OR checkout_path LIKE '/%');

-- A machine's home directory, the last one a report named: a report whose disk part did not finish names none, and
-- the home stays. Filled from each machine's checkpointed report.
ALTER TABLE machines ADD COLUMN home TEXT;
UPDATE machines SET home = (
  SELECT v->>'path'
  FROM jsonb_array_elements(CASE WHEN jsonb_typeof(last_report->'machine'->'volumes') = 'array'
    THEN last_report->'machine'->'volumes' ELSE '[]'::jsonb END) v
  WHERE v->'roles' @> '"home"'::jsonb AND v->>'path' LIKE '/%'
  LIMIT 1);

-- No machine switches paths silently. Before this release a machine without a row took
-- <home>/development/<owner>/<repo> from the repository URL; from it, such a machine follows the coordinator's
-- layout. So every pair of a machine and a repository that was used, and has no row, gets one with the path it
-- resolves to today: a launch item, a session's working directory or a projects volume of the machine's report
-- shows a directory, and the directory is that path for one of the repositories (of the session's project, when it
-- names one). A pair never used follows the new layout.
WITH homes AS (
  SELECT m.id AS machine_id, rtrim(m.home, '/') AS home
  FROM machines m WHERE m.revoked_at IS NULL AND m.home LIKE '/%' AND rtrim(m.home, '/') <> ''
),
dirs AS (
  SELECT s.machine_id, s.project_id, s.launch_spec->'project'->>'checkout_path' AS dir
    FROM sessions s WHERE jsonb_typeof(s.launch_spec->'project') = 'object'
  UNION
  SELECT s.machine_id, s.project_id, s.cwd FROM sessions s WHERE s.cwd IS NOT NULL
  UNION
  SELECT m.id, NULL, v->>'path'
  FROM machines m,
    jsonb_array_elements(CASE WHEN jsonb_typeof(m.last_report->'machine'->'volumes') = 'array'
      THEN m.last_report->'machine'->'volumes' ELSE '[]'::jsonb END) v
  WHERE v->'roles' @> '"projects"'::jsonb
),
below AS (
  -- The part of each directory below <home>/development/, by its first two segments.
  SELECT d.machine_id, d.project_id, h.home,
    split_part(substr(d.dir, length(h.home) + 14), '/', 1) AS owner_part,
    split_part(substr(d.dir, length(h.home) + 14), '/', 2) AS repo_part
  FROM dirs d JOIN homes h ON h.machine_id = d.machine_id
  WHERE d.dir IS NOT NULL AND left(d.dir, length(h.home) + 13) = h.home || '/development/'
),
urls AS (
  SELECT r.id, r.project_id,
    rtrim(CASE WHEN right(rtrim(btrim(r.repo_url), '/'), 4) = '.git'
      THEN left(rtrim(btrim(r.repo_url), '/'), length(rtrim(btrim(r.repo_url), '/')) - 4)
      ELSE rtrim(btrim(r.repo_url), '/') END, '/') AS url
  FROM repositories r
)
INSERT INTO repository_checkouts (repository_id, machine_id, path)
SELECT DISTINCT u.id, b.machine_id, b.home || '/development/' || b.owner_part || '/' || b.repo_part
FROM below b JOIN urls u ON (b.project_id IS NULL OR b.project_id = u.project_id)
WHERE b.owner_part <> '' AND b.repo_part <> ''
  AND right(u.url, length(b.owner_part) + length(b.repo_part) + 2) IN
    ('/' || b.owner_part || '/' || b.repo_part, ':' || b.owner_part || '/' || b.repo_part)
  AND NOT EXISTS (SELECT 1 FROM repository_checkouts c WHERE c.repository_id = u.id AND c.machine_id = b.machine_id)
ON CONFLICT (repository_id, machine_id) DO NOTHING;
