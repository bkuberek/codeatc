-- The project settings "Keep done items on the board for N days" and "Show at most M done items" (work.md, "The Work
-- page", Archived done items): the Work page filters the done items past either out of its views, and nothing else
-- reads them. Defaults for existing projects too; no row is rewritten.
ALTER TABLE projects ADD COLUMN done_keep_days INTEGER NOT NULL DEFAULT 7 CHECK (done_keep_days BETWEEN 0 AND 3650);
ALTER TABLE projects ADD COLUMN done_max_items INTEGER NOT NULL DEFAULT 20 CHECK (done_max_items BETWEEN 0 AND 1000);
