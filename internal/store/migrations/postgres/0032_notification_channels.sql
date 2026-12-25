ALTER TABLE notification_destinations DROP CONSTRAINT notification_destinations_provider_check;
ALTER TABLE notification_destinations ADD CONSTRAINT notification_destinations_provider_check CHECK(provider IN ('webpush','ntfy','discord','telegram','google_chat','slack','webhook','pushover','gotify','matrix','email'));
