ALTER TABLE project_roles ADD COLUMN machine_choice TEXT NOT NULL DEFAULT 'configured' CHECK (machine_choice IN ('configured', 'choose'));
