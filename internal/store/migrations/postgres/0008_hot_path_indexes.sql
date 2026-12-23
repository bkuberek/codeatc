-- The console looks for expired launches every 5 seconds and counts each project's recent messages every 30;
-- without these indexes both read the whole table.
CREATE INDEX sessions_pending_launch ON sessions (launch_expires_at) WHERE state = 'pending';
CREATE INDEX messages_created ON messages (created_at);
