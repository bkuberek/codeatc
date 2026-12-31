-- The newest unattributed reading of a machine's window (data-model.md, provider_windows): CurrentProviderWindows
-- seeks each machine's window names and its newest reading here instead of ranking the whole history. Readings of
-- a subscription use provider_windows_subscription.
CREATE INDEX provider_windows_unattributed ON provider_windows (machine_id, provider, window_name, observed_at)
  WHERE subscription_id IS NULL;
