-- Worker apps: an app that isn't a website (a Discord bot, a queue consumer).
-- It has no hostname or port, no route in Caddy and no public name. Its
-- deploys stop the old version before starting the new one, since two copies
-- of a bot would both act on every event. The kind is chosen when the app is
-- registered and never changes.
ALTER TABLE apps ADD COLUMN kind text NOT NULL DEFAULT 'web'
    CONSTRAINT apps_kind_check CHECK (kind IN ('web', 'worker'));

-- A website has both a hostname and a port; a worker has neither. NULLs don't
-- collide under UNIQUE, so any number of workers have no hostname. The
-- existing checks on both columns pass for NULL.
ALTER TABLE apps ALTER COLUMN hostname DROP NOT NULL;
ALTER TABLE apps ALTER COLUMN port DROP NOT NULL;
ALTER TABLE apps ADD CONSTRAINT apps_web_address_check
    CHECK (CASE kind
        WHEN 'web' THEN hostname IS NOT NULL AND port IS NOT NULL
        ELSE hostname IS NULL AND port IS NULL
    END);
ALTER TABLE apps ADD CONSTRAINT apps_public_name_web_check
    CHECK (public_name IS NULL OR kind = 'web');

-- Where a worker's data volume (ops-data-<name>) is mounted in its container;
-- NULL for none. Workers only: a website's deploy runs the old and new
-- versions side by side, and both would write to the same files. An
-- absolute, clean path, never the root.
ALTER TABLE apps ADD COLUMN data_path text
    CONSTRAINT apps_data_path_check CHECK (
        data_path IS NULL OR (
            kind = 'worker'
            AND data_path ~ '^(/[A-Za-z0-9._-]+)+$'
            AND data_path !~ '(^|/)\.\.?(/|$)'
        ));
