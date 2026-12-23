-- A project's colour in the web UI (console-api.md, "Web UI"): '#rrggbb' in lowercase, or NULL for the colour the
-- UI derives from the project's slug. Every project starts with none.
ALTER TABLE projects ADD COLUMN color TEXT CHECK (color ~ '^#[0-9a-f]{6}$');
