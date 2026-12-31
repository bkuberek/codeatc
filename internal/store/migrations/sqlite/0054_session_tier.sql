-- The tier a launch ran at (proposal 0011, slice E0; metrics.md, "Spend per task"): light, standard or deep once
-- slice E1 lets a launch name one. Empty until then, and for every existing row and observed session, so the ledger
-- can group by it from the start. Adding a column with a constant default rewrites no row.
ALTER TABLE sessions ADD COLUMN tier TEXT NOT NULL DEFAULT '';
