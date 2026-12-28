-- Subscription merges locate retained attribution without scanning all slots.
CREATE INDEX usage_slot_subscription ON usage_slot(subscription_id);
-- Repair and expire raw UTC days through an indexed time range.
CREATE INDEX usage_minute_time ON usage_minute(minute_at);
-- Find the first telemetry slot of a machine/provider without scanning history.
CREATE INDEX usage_slot_machine_provider ON usage_slot(machine_id,provider,slot_at);
