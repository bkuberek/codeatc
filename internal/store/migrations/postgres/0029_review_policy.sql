ALTER TABLE projects ADD COLUMN review_policy TEXT NOT NULL DEFAULT 'other_provider'
  CHECK (review_policy IN ('reviewer_role', 'coordinator_chooses', 'other_provider'));
