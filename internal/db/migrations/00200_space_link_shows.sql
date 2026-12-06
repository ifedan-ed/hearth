-- +goose Up
-- What a whole space's public link includes beyond its pages and wiki
-- (internal/spaces include.go), chosen by its manager: "news", one
-- folder ("files:<library id>:<folder>") and the home's tables
-- ("list:<table id>"). Every link made before this release gets {news}:
-- what it showed then, nothing more; a release from before this one
-- never reads the column, and the default fills it for the links it
-- makes. A constant default is a metadata-only change, so the lock is
-- held for a moment.
SET LOCAL lock_timeout = '5s';
ALTER TABLE public_links ADD COLUMN shows text[] NOT NULL DEFAULT '{news}';

-- +goose Down
ALTER TABLE public_links DROP COLUMN shows;
