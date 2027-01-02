CREATE TABLE annotations (
 id TEXT NOT NULL PRIMARY KEY,
 attachment_id TEXT NOT NULL REFERENCES attachments(id) ON DELETE CASCADE,
 anchor TEXT NOT NULL CHECK (anchor IN ('file','point','quote','line','page')),
 x REAL CHECK (x BETWEEN 0 AND 1),
 y REAL CHECK (y BETWEEN 0 AND 1),
 page INTEGER CHECK (page > 0),
 line INTEGER CHECK (line > 0),
 quote TEXT,
 text TEXT NOT NULL CHECK (length(CAST(text AS BLOB)) BETWEEN 1 AND 2000),
 state TEXT NOT NULL DEFAULT 'draft' CHECK (state IN ('draft','sent')),
 created_at INTEGER NOT NULL,
 updated_at INTEGER NOT NULL,
 sent_message_id TEXT REFERENCES messages(id) ON DELETE SET NULL
);
CREATE INDEX annotations_attachment ON annotations(attachment_id,created_at,id);
