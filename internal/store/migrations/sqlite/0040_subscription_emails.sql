-- A detected subscription is shown by its account's email unless the owner named it (metrics.md, "Subscription
-- names"). A name that is not the generated one of its provider was the owner's.
ALTER TABLE subscriptions ADD COLUMN email TEXT;
ALTER TABLE subscriptions ADD COLUMN owner_named BOOLEAN DEFAULT FALSE NOT NULL;
UPDATE subscriptions SET owner_named = TRUE
WHERE NOT ((provider = 'claude' AND name GLOB 'Claude subscription [1-9]*' AND substr(name, 21) NOT GLOB '*[^0-9]*')
        OR (provider = 'codex' AND name GLOB 'Codex subscription [1-9]*' AND substr(name, 20) NOT GLOB '*[^0-9]*'));
