-- When the plan_type of a subscription was observed (epoch ms, the occurred_at of the report that set it). A report
-- that is older than this does not change the plan: an offline machine's backlog never rewinds it. NULL for a
-- subscription whose plan was set before this column existed: any report may replace that plan.
ALTER TABLE subscriptions ADD COLUMN plan_observed_at INTEGER;
