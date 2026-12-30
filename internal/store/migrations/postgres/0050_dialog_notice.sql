-- The generation of a session whose dialog before its first prompt the console has told (terminal.md, "First-run
-- dialogs"): atcd's session.dialog_waiting and discovery's awaiting_dialog tell the owner and the coordinator once
-- per generation between them. NULL: never told.
ALTER TABLE sessions ADD COLUMN dialog_noticed_generation INTEGER;
