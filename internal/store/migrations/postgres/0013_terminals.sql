-- Machine terminals (terminal.md, "Machine terminals"; data-model.md, "Terminals"): the owner's shells on a machine,
-- in tmux sessions on the console's socket. A terminal is not a session, and nothing that reads sessions reads this
-- table.
CREATE TABLE terminals (
  id                 TEXT    PRIMARY KEY,
  machine_id         TEXT    NOT NULL REFERENCES machines (id),
  state              TEXT    NOT NULL CHECK (state IN ('pending', 'open', 'closed')),
  cwd                TEXT,
  shell              TEXT,
  tmux_target        TEXT,
  pid                INT,
  process_started_at BIGINT,
  requested_at BIGINT NOT NULL, expires_at BIGINT NOT NULL, opened_at BIGINT,
  close_requested_at BIGINT, closed_at BIGINT,
  close_reason       TEXT    CHECK (close_reason IN ('closed', 'exited', 'idle', 'open_failed', 'open_expired',
                                                     'process_gone', 'machine_revoked')),
  stray              BOOLEAN NOT NULL DEFAULT false,
  created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL
);
CREATE INDEX terminals_machine_live ON terminals (machine_id) WHERE state <> 'closed' OR stray;
CREATE INDEX terminals_closed       ON terminals (closed_at) WHERE state = 'closed';

-- The subject kinds of every event proposal 0002 adds, widened once: terminals, schedules and owner requests. One
-- statement scans events once; the runner applies the file in one transaction, so NOT VALID then VALIDATE would hold
-- the lock as long. Every stored row passes, since the old check was narrower.
ALTER TABLE events
  DROP CONSTRAINT events_subject_kind_check,
  ADD CONSTRAINT events_subject_kind_check
    CHECK (subject_kind IN ('machine', 'session', 'project', 'message', 'approval', 'join_grant', 'console',
                            'terminal', 'schedule', 'request'));
