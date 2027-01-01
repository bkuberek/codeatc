-- Proposal 0011, slice E1, tiers (coordinators.md, "Tiers"; roles.md, "Tiers"). sessions.tier_reason is the
-- coordinator's one line on why it chose the launch's tier, recorded beside sessions.tier (0054); project_roles.tier
-- binds a role to one of the project's tiers instead of a model and effort of its own. Both are empty for every
-- existing row; a constant default rewrites no row.
ALTER TABLE sessions ADD COLUMN tier_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE project_roles ADD COLUMN tier TEXT NOT NULL DEFAULT '';
