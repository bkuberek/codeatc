-- UTC usage slots and the original-zone boundary of retained legacy days.
CREATE TABLE usage_slot (
 machine_id TEXT NOT NULL,
 provider TEXT NOT NULL CHECK (provider IN ('claude','codex')),
 provider_session_id TEXT NOT NULL DEFAULT '',
 model TEXT NOT NULL,
 subscription_bucket TEXT NOT NULL DEFAULT '',
 subscription_id TEXT REFERENCES subscriptions(id),
 lane_id TEXT NOT NULL DEFAULT '',
 generation INTEGER NOT NULL DEFAULT 0,
 project_id TEXT NOT NULL DEFAULT '',
 slot_at INTEGER NOT NULL CHECK (slot_at % 900000 = 0),
 from_ms INTEGER NOT NULL,
 to_ms INTEGER NOT NULL,
 input_tokens INTEGER NOT NULL DEFAULT 0,
 output_tokens INTEGER NOT NULL DEFAULT 0,
 cache_read_tokens INTEGER NOT NULL DEFAULT 0,
 cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
 reasoning_tokens INTEGER NOT NULL DEFAULT 0,
 cost_usd REAL,
 active_ms INTEGER NOT NULL DEFAULT 0,
 request_count INTEGER NOT NULL DEFAULT 0,
 error_count INTEGER NOT NULL DEFAULT 0,
 updated_at INTEGER NOT NULL,
 PRIMARY KEY (machine_id,provider,provider_session_id,model,subscription_bucket,lane_id,generation,project_id,slot_at),
 CHECK (from_ms >= slot_at AND to_ms <= slot_at + 900000 AND from_ms < to_ms)
);
CREATE INDEX usage_slot_time ON usage_slot(slot_at);
CREATE INDEX usage_slot_project ON usage_slot(project_id,slot_at);
CREATE INDEX usage_slot_machine ON usage_slot(machine_id,slot_at);
CREATE TABLE usage_slot_cutover (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 time_zone TEXT NOT NULL,
 cutover_at INTEGER NOT NULL,
 legacy_days INTEGER NOT NULL,
 rolled_at INTEGER NOT NULL
);
CREATE TABLE usage_legacy_day (
 day TEXT PRIMARY KEY,
 time_zone TEXT NOT NULL,
 from_ms INTEGER NOT NULL,
 to_ms INTEGER NOT NULL CHECK (to_ms > from_ms)
);
