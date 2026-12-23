-- The owner's own prompts for a project (coordinators.md, "Opening prompts"): the opening prompt of a coordinator,
-- which replaces the coordinator brief when it is not empty, and the instructions put before the opening prompt of
-- every worker launched in the project. Empty means the console's default.
ALTER TABLE projects ADD COLUMN coordinator_prompt TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN worker_prompt TEXT NOT NULL DEFAULT '';
