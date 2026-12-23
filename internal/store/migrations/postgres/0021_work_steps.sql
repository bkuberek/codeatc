-- atc_progress's steps (work.md, "atc_progress"; data-model.md, "Sessions and generations"): how many steps of its
-- item a session has done, and how many it has in all. Both are null until a session reports them, and set or
-- cleared together. No row is rewritten: the columns are nullable.

ALTER TABLE sessions
  ADD COLUMN work_done  INT CHECK (work_done >= 0),
  ADD COLUMN work_total INT CHECK (work_total >= 1),
  ADD CONSTRAINT sessions_work_steps_check CHECK ((work_done IS NULL) = (work_total IS NULL) AND (work_done IS NULL OR work_done <= work_total));
