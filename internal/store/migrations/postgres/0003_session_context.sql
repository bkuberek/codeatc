-- The context window use of a session, as the provider counts it (metrics.md, "Context use"). NULL when unknown.
ALTER TABLE session_usage
  ADD COLUMN context_used_tokens BIGINT,
  ADD COLUMN context_window_tokens BIGINT CHECK (context_window_tokens > 0),
  ADD COLUMN context_pct NUMERIC(5, 2) CHECK (context_pct BETWEEN 0 AND 100);
