-- +goose Up
-- Photos (docs/photos.md), step 1: the index over files already in
-- Hearth, and the base every later step builds on.
--
-- Photos are ordinary files. These tables are an index and a view over
-- fs_entries: drop them and every picture is still in its folder. What a
-- person decides by hand (archive, hidden; albums and names later) is a
-- row here, so it is in the nightly database backup.
--
-- Later steps add their own tables in their own migrations: albums
-- (photo_albums, photo_album_assets), the backup ledger
-- (photo_backup_items), people and faces (photo_people, photo_faces),
-- the import ledger (importkit). They hang on photo_assets.file_id; the
-- columns they will fill on photo_assets (place names, description,
-- rating) are here already, because adding a column to a table of a
-- hundred thousand rows later is the painful part.

-- One row per person who has used Photos: the library's version (it
-- grows with every change to what the timeline shows, so a cached
-- timeline knows it is stale) and their own switches. faces and places:
-- NULL follows the instance's setting (PHOTOS_FACES, PHOTOS_PLACES).
CREATE TABLE photo_libraries (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    version    bigint NOT NULL DEFAULT 1,
    faces      boolean,
    places     boolean,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- The folders a person's timeline shows. path is in their own tree
-- ("/Photos", "/Shared with me/Holiday"); storage_key and root are where
-- it was found last (the storage and the path inside it), so the index
-- can tell which people a changed file concerns without asking every
-- person's tree. state: ok; missing (the folder or the share is gone:
-- nothing shown from it until it is back).
CREATE TABLE photo_sources (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    path        text NOT NULL CHECK (path ~ '^/' AND length(path) <= 4096),
    kind        text NOT NULL CHECK (kind IN ('photos', 'folder')),
    storage_key text NOT NULL,
    root        text NOT NULL,
    state       text NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'missing')),
    added_at    timestamptz NOT NULL DEFAULT now(),
    scanned_at  timestamptz,
    UNIQUE (user_id, path)
);
CREATE INDEX photo_sources_storage ON photo_sources (storage_key) WHERE state = 'ok';
CREATE UNIQUE INDEX photo_sources_one_photos ON photo_sources (user_id) WHERE kind = 'photos';

-- One row per picture or video in anyone's source: what the file itself
-- says, the same for everyone who sees it. Keyed by the file's id, which
-- survives renames, moves and the trash, so reorganising in Files loses
-- nothing. The row goes with the file (cascade) when it is deleted for
-- good.
CREATE TABLE photo_assets (
    file_id      bigint PRIMARY KEY REFERENCES fs_entries (id) ON DELETE CASCADE,
    -- The file's etag when it was last read: a different one means the
    -- picture changed and is read again.
    etag         text NOT NULL DEFAULT '',
    kind         text NOT NULL CHECK (kind IN ('photo', 'video')),
    mime         text NOT NULL,
    -- The file's SHA-256 is kept here until fs_entries gains its own
    -- content_hash (the sync server feed's migration); then Photos reads
    -- that column and this one stays only as the hash when first seen.
    -- SHA-1 as well: Immich's checksum, so an import from it can tell
    -- "already here" without downloading (step 2). first_sha256 is the
    -- hash when first seen, so an edited photo is still recognised by the
    -- phone as backed up (step 3).
    sha256       bytea,
    sha1         bytea,
    first_sha256 bytea,
    -- When: the instant (UTC), the wall-clock time where it was taken,
    -- and the offset between them when the file says it (NULL: unknown,
    -- the local time is then the camera's clock as written). date_source
    -- says where the date came from.
    taken_at     timestamptz NOT NULL,
    taken_local  timestamp NOT NULL,
    tz_offset    smallint CHECK (tz_offset BETWEEN -1080 AND 1080),
    date_source  text NOT NULL DEFAULT 'file' CHECK (date_source IN ('exif', 'video', 'file', 'manual', 'import')),
    -- The picture: shown size (after orientation), the orientation the
    -- file asks for (1-8), a video's length.
    width        int NOT NULL DEFAULT 0,
    height       int NOT NULL DEFAULT 0,
    orientation  smallint NOT NULL DEFAULT 1 CHECK (orientation BETWEEN 1 AND 8),
    duration_ms  int NOT NULL DEFAULT 0,
    -- ThumbHash (github.com/evanw/thumbhash): about 25 bytes that draw a
    -- blurred picture of the right shape and colours at once.
    thumbhash    bytea,
    camera_make  text NOT NULL DEFAULT '',
    camera_model text NOT NULL DEFAULT '',
    lens         text NOT NULL DEFAULT '',
    -- The rest of the EXIF worth showing (exposure, aperture, ISO, focal
    -- length, software), as read.
    exif         jsonb NOT NULL DEFAULT '{}',
    -- Where (kept privately: shown only by the Places step, behind the
    -- person's switch). Place names are filled by that step.
    latitude     double precision,
    longitude    double precision,
    altitude     double precision,
    place_city    text NOT NULL DEFAULT '',
    place_region  text NOT NULL DEFAULT '',
    place_country text NOT NULL DEFAULT '',
    -- Shots that belong to another: a Live Photo's video under its still
    -- (paired by Apple's content identifier, live_id), a RAW under the
    -- JPEG or HEIC of the same shot (same folder and name). The timeline
    -- shows the parent only, with a mark. ON DELETE SET NULL: a child
    -- whose parent goes shows on its own again.
    parent_id    bigint REFERENCES photo_assets (file_id) ON DELETE SET NULL,
    role         text NOT NULL DEFAULT '' CHECK (role IN ('', 'live', 'raw')),
    live_id      text NOT NULL DEFAULT '',
    -- A RAW's embedded JPEG preview (offset and length in the file):
    -- what its thumbnails are made from, without demosaicing.
    raw_preview_offset bigint NOT NULL DEFAULT 0,
    raw_preview_length int NOT NULL DEFAULT 0,
    -- Filled by later steps (import, albums, the editor).
    description  text NOT NULL DEFAULT '',
    rating       smallint NOT NULL DEFAULT 0 CHECK (rating BETWEEN 0 AND 5),
    indexed_at   timestamptz
);
CREATE INDEX photo_assets_live ON photo_assets (live_id) WHERE live_id <> '';
CREATE INDEX photo_assets_parent ON photo_assets (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX photo_assets_sha256 ON photo_assets (sha256) WHERE sha256 IS NOT NULL;
CREATE INDEX photo_assets_sha1 ON photo_assets (sha1) WHERE sha1 IS NOT NULL;

-- A picture's shape for the timeline's layout in one byte: its aspect
-- ratio (width over height, as shown) on a log scale from 1:8 to 8:1, so
-- a hundred thousand shapes are 100 KB. 128 is square, and what a picture
-- not yet read gets. internal/photos ShapeOf and the web's shapeRatio are
-- the same formula (a test holds them together).
CREATE FUNCTION photo_shape(w int, h int) RETURNS smallint LANGUAGE sql IMMUTABLE PARALLEL SAFE RETURN
    CASE WHEN w > 0 AND h > 0 THEN greatest(0, least(255, round((ln(w::float8 / h) / ln(2) + 3) / 6 * 255)))::smallint
         ELSE 128::smallint END;

-- What each person's timeline holds: one row per person and asset in one
-- of their sources, with their own marks. The ordering columns are copied
-- from photo_assets (taken_local, shape, video) so the timeline's spine
-- is one index-only scan, never a join over a hundred thousand rows.
-- shown is false for a child (a Live Photo's video, a RAW) whose parent
-- the same person sees.
CREATE TABLE photo_items (
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id     bigint NOT NULL REFERENCES photo_assets (file_id) ON DELETE CASCADE,
    source_id   bigint NOT NULL REFERENCES photo_sources (id) ON DELETE CASCADE,
    taken_local timestamp NOT NULL,
    -- The picture's shape for the layout: its aspect ratio on a log
    -- scale, one byte (photos.ShapeOf).
    shape       smallint NOT NULL DEFAULT 128 CHECK (shape BETWEEN 0 AND 255),
    video       boolean NOT NULL DEFAULT false,
    shown       boolean NOT NULL DEFAULT true,
    archived    boolean NOT NULL DEFAULT false,
    hidden      boolean NOT NULL DEFAULT false,
    PRIMARY KEY (user_id, file_id)
);
CREATE INDEX photo_items_timeline ON photo_items (user_id, taken_local DESC, file_id DESC) INCLUDE (shape, video, source_id)
    WHERE shown AND NOT archived AND NOT hidden;
CREATE INDEX photo_items_marked ON photo_items (user_id, taken_local DESC, file_id DESC) INCLUDE (shape, video, source_id, archived, hidden)
    WHERE shown AND (archived OR hidden);
CREATE INDEX photo_items_file ON photo_items (file_id);
CREATE INDEX photo_items_source ON photo_items (source_id);

-- A library's version grows whenever what its timeline shows changes:
-- rows in or out, a date or shape corrected, a mark set. One place, so no
-- code path can forget it.
-- +goose StatementBegin
CREATE FUNCTION photo_items_bump() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        UPDATE photo_libraries SET version = version + 1 WHERE user_id IN (SELECT DISTINCT user_id FROM old_rows);
    ELSIF TG_OP = 'INSERT' THEN
        UPDATE photo_libraries SET version = version + 1 WHERE user_id IN (SELECT DISTINCT user_id FROM new_rows);
    ELSE
        UPDATE photo_libraries SET version = version + 1 WHERE user_id IN (
            SELECT DISTINCT n.user_id FROM new_rows n JOIN old_rows o USING (user_id, file_id)
            WHERE (n.taken_local, n.shape, n.video, n.shown, n.archived, n.hidden)
                  IS DISTINCT FROM (o.taken_local, o.shape, o.video, o.shown, o.archived, o.hidden));
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER photo_items_bump_ins AFTER INSERT ON photo_items REFERENCING NEW TABLE AS new_rows
    FOR EACH STATEMENT EXECUTE FUNCTION photo_items_bump();
CREATE TRIGGER photo_items_bump_upd AFTER UPDATE ON photo_items REFERENCING NEW TABLE AS new_rows OLD TABLE AS old_rows
    FOR EACH STATEMENT EXECUTE FUNCTION photo_items_bump();
CREATE TRIGGER photo_items_bump_del AFTER DELETE ON photo_items REFERENCING OLD TABLE AS old_rows
    FOR EACH STATEMENT EXECUTE FUNCTION photo_items_bump();

-- Each person's timeline order, prepared (docs/photos.md 10.2): the
-- spine of the filter-free timeline at one version of the library,
-- packed (photos.encodeSpine), so opening Photos on any instance is a
-- read of one value, not a scan of a hundred thousand rows. A spine whose
-- version is not the library's is stale and made again.
CREATE TABLE photo_spines (
    user_id bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    version bigint NOT NULL,
    data    bytea NOT NULL
);

-- The pipeline's state: one row per asset and stage (meta, thumb,
-- preview now; embed, faces, video, text later). "What is left" is a
-- query on this table, so a restart loses nothing and one bad file never
-- blocks another. tool names what did it (and its version), so a later
-- change of tool or model can mark rows stale.
CREATE TABLE photo_stages (
    file_id    bigint NOT NULL REFERENCES photo_assets (file_id) ON DELETE CASCADE,
    stage      text NOT NULL CHECK (stage IN ('meta', 'thumb', 'preview', 'embed', 'faces', 'video', 'text')),
    state      text NOT NULL CHECK (state IN ('waiting', 'done', 'failed', 'skipped')),
    tool       text NOT NULL DEFAULT '',
    attempts   int NOT NULL DEFAULT 0,
    error      text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (file_id, stage)
);
CREATE INDEX photo_stages_open ON photo_stages (stage, state) WHERE state IN ('waiting', 'failed');

-- +goose Down
DROP TABLE photo_spines, photo_stages, photo_items, photo_assets, photo_sources, photo_libraries;
DROP FUNCTION photo_items_bump();
DROP FUNCTION photo_shape(int, int);
