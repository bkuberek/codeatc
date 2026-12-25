-- sqlite-rebuild: disable foreign keys before the transaction.
CREATE TABLE notification_destinations_new (
 id TEXT PRIMARY KEY, label TEXT NOT NULL, provider TEXT NOT NULL CHECK(provider IN ('webpush','ntfy','discord','telegram','google_chat','slack','webhook','pushover','gotify','matrix','email')),
 enabled BOOLEAN NOT NULL DEFAULT false, is_primary BOOLEAN NOT NULL DEFAULT false, fanout BOOLEAN NOT NULL DEFAULT false,
 private_alert BOOLEAN NOT NULL DEFAULT false, include_link BOOLEAN NOT NULL DEFAULT true,
 allow_private BOOLEAN NOT NULL DEFAULT false, secret TEXT NOT NULL, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL,
 last_sent_at BIGINT NOT NULL DEFAULT 0, last_test_at BIGINT NOT NULL DEFAULT 0
);
INSERT INTO notification_destinations_new (id,label,provider,enabled,is_primary,fanout,private_alert,include_link,allow_private,secret,created_at,updated_at,last_sent_at,last_test_at) SELECT id,label,provider,enabled,is_primary,fanout,private_alert,include_link,allow_private,secret,created_at,updated_at,last_sent_at,last_test_at FROM notification_destinations;
DROP TABLE notification_destinations;
ALTER TABLE notification_destinations_new RENAME TO notification_destinations;
CREATE UNIQUE INDEX notification_primary ON notification_destinations(is_primary) WHERE is_primary = true;
