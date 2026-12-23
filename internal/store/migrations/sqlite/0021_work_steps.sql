-- atc_progress's steps (work.md, "atc_progress"), the twin of Postgres's 0021: how many steps of its item a session
-- has done, and how many it has in all. SQLite cannot add a table constraint, so the store checks that both are set
-- together and that done is at most total.

ALTER TABLE sessions ADD COLUMN work_done INTEGER CHECK (work_done >= 0);
ALTER TABLE sessions ADD COLUMN work_total INTEGER CHECK (work_total >= 1);
