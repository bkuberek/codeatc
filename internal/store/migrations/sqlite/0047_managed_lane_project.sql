-- Restore managed ownership from the immutable launch project.
UPDATE sessions SET project_id = json_extract(launch_spec, '$.project.id')
WHERE kind = 'managed' AND EXISTS (SELECT 1 FROM projects WHERE id = json_extract(launch_spec, '$.project.id'))
  AND (project_id IS NULL OR project_id <> json_extract(launch_spec, '$.project.id'));
