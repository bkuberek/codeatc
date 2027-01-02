ALTER TABLE messages ADD COLUMN item TEXT;
CREATE INDEX messages_item ON messages (item, created_at) WHERE item IS NOT NULL;
