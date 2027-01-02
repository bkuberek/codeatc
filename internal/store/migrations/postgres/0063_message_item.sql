ALTER TABLE messages ADD COLUMN item TEXT;
ALTER TABLE messages ADD COLUMN item_project_id TEXT REFERENCES projects(id);
CREATE INDEX messages_item ON messages (item_project_id, item, created_at) WHERE item IS NOT NULL;
ALTER TABLE sessions ADD COLUMN work_item_project_id TEXT;
ALTER TABLE sessions ADD COLUMN work_item_generation INTEGER;
ALTER TABLE sessions ADD COLUMN work_item_ref TEXT;
