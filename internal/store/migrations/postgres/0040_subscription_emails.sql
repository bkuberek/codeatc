-- A detected subscription is shown by its account's email unless the owner named it (metrics.md, "Subscription
-- names"). A name that is not the generated one of its provider was the owner's.
ALTER TABLE subscriptions ADD COLUMN email TEXT;
ALTER TABLE subscriptions ADD COLUMN owner_named BOOLEAN NOT NULL DEFAULT false;
UPDATE subscriptions SET owner_named = true
WHERE NOT ((provider = 'claude' AND name ~ '^Claude subscription [1-9][0-9]*$')
        OR (provider = 'codex' AND name ~ '^Codex subscription [1-9][0-9]*$'));
