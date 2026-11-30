-- +goose Up
-- Office has one engine, Hearth Office (decisions.md, 2026-11-28,
-- "Hearth Office only"): the engine choice and Collabora's two addresses
-- go. What engine = 'none' meant, Office switched off, stays as its own
-- switch; every other stored engine becomes Office on.
ALTER TABLE office_settings ADD COLUMN enabled boolean NOT NULL DEFAULT true;
UPDATE office_settings SET enabled = (engine <> 'none');
ALTER TABLE office_settings
    DROP COLUMN engine,
    DROP COLUMN collabora_url,
    DROP COLUMN collabora_internal_url;

-- +goose Down
ALTER TABLE office_settings
    ADD COLUMN engine text NOT NULL DEFAULT 'hearth-office'
        CHECK (engine IN ('hearth-office', 'collabora', 'none')),
    ADD COLUMN collabora_url text NOT NULL DEFAULT '',
    ADD COLUMN collabora_internal_url text NOT NULL DEFAULT '';
UPDATE office_settings SET engine = CASE WHEN enabled THEN 'hearth-office' ELSE 'none' END;
ALTER TABLE office_settings DROP COLUMN enabled;
