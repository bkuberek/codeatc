-- Slice W4 of proposal 0012 (coordinators.md, "Leads"): whether a session is an on-demand lead. 0 is not one, 1 a lead
-- the project's coordinator launched into a stream, 2 a sub-lead a lead launched into its own stream at lead_depth 3.
-- A lead holds the coordinator role, yet counts on its machine's cap and in its project's launch rate.
ALTER TABLE sessions ADD COLUMN lead SMALLINT NOT NULL DEFAULT 0 CHECK (lead IN (0, 1, 2));
