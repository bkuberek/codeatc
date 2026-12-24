CREATE TABLE notification_destinations (
 id TEXT PRIMARY KEY, label TEXT NOT NULL, provider TEXT NOT NULL CHECK(provider IN ('webpush','ntfy','discord','telegram','google_chat','slack','webhook')),
 enabled BOOLEAN NOT NULL DEFAULT false, is_primary BOOLEAN NOT NULL DEFAULT false, fanout BOOLEAN NOT NULL DEFAULT false,
 private_alert BOOLEAN NOT NULL DEFAULT false, include_link BOOLEAN NOT NULL DEFAULT true,
 allow_private BOOLEAN NOT NULL DEFAULT false, secret TEXT NOT NULL, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
 last_sent_at BIGINT NOT NULL DEFAULT 0, last_test_at BIGINT NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX notification_primary ON notification_destinations(is_primary) WHERE is_primary = true;
CREATE TABLE notification_devices (
 id TEXT PRIMARY KEY REFERENCES notification_destinations(id) ON DELETE CASCADE,
 label TEXT NOT NULL, created_at BIGINT NOT NULL
);
CREATE TABLE notification_rules (scope TEXT PRIMARY KEY, config TEXT NOT NULL);
CREATE TABLE notification_secrets (id TEXT PRIMARY KEY, secret TEXT NOT NULL);
CREATE TABLE notification_attention (kind TEXT NOT NULL, source_id TEXT NOT NULL, seen_at BIGINT NOT NULL, PRIMARY KEY(kind,source_id));
CREATE TABLE notification_jobs (
 id TEXT PRIMARY KEY, destination_id TEXT NOT NULL REFERENCES notification_destinations(id) ON DELETE CASCADE,
 kind TEXT NOT NULL, source_id TEXT NOT NULL, transition TEXT NOT NULL, project_id TEXT NOT NULL DEFAULT '',
 created_at BIGINT NOT NULL, due_at BIGINT NOT NULL, first_attempt_at BIGINT NOT NULL DEFAULT 0,
 attempts INTEGER NOT NULL DEFAULT 0, batch_id TEXT NOT NULL DEFAULT '', lease_until BIGINT NOT NULL DEFAULT 0,
 payload TEXT NOT NULL DEFAULT '',
 UNIQUE(kind,source_id,transition,destination_id)
);
CREATE INDEX notification_jobs_due ON notification_jobs(due_at,lease_until);
CREATE TABLE notification_log (
 id TEXT PRIMARY KEY, delivery_id TEXT NOT NULL, destination_id TEXT NOT NULL, destination_label TEXT NOT NULL,
 kind TEXT NOT NULL, source_id TEXT NOT NULL, time BIGINT NOT NULL, attempts INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('held','skipped_seen','accepted','retrying','failed','expired')),
 http_status INTEGER NOT NULL DEFAULT 0, error_code TEXT NOT NULL DEFAULT ''
);
CREATE INDEX notification_log_time ON notification_log(time);
CREATE INDEX notification_log_destination ON notification_log(destination_id,time DESC,id DESC);
