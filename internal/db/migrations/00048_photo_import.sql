-- +goose Up
-- Photos step 2 (docs/photos.md section 9): the import from Immich, and
-- the ledger every importer shares (internal/importkit).

-- The Nextcloud importer's ledger becomes every importer's: renamed, and
-- keyed by the importer too, so the photo importers keep their records
-- beside Nextcloud's and the two never mix. Rows already there (the
-- Nextcloud copies run so far) become importer 'nextcloud', unchanged, so
-- a rerun of `hearth import nextcloud` finds every one.
-- kind gains the photo importers' kinds: asset (a photo or video), album,
-- person, and cursor (the time a complete run began, from which the next
-- run asks the source only for what changed).
ALTER TABLE ncimport_items RENAME TO import_items;
ALTER TABLE import_items RENAME CONSTRAINT ncimport_items_pkey TO import_items_pkey;
ALTER TABLE import_items RENAME CONSTRAINT ncimport_items_user_id_fkey TO import_items_user_id_fkey;
ALTER TABLE import_items ADD COLUMN importer text NOT NULL DEFAULT 'nextcloud' CHECK (importer IN ('nextcloud', 'immich'));
ALTER TABLE import_items ALTER COLUMN importer DROP DEFAULT;
ALTER TABLE import_items DROP CONSTRAINT import_items_pkey;
ALTER TABLE import_items ADD CONSTRAINT import_items_pkey PRIMARY KEY (user_id, importer, source, kind, source_id);
ALTER TABLE import_items DROP CONSTRAINT ncimport_items_kind_check;
ALTER TABLE import_items ADD CONSTRAINT import_items_kind_check CHECK (kind IN ('calendar', 'event', 'subscription', 'addressbook',
    'contact', 'notebook', 'note', 'folder', 'file', 'asset', 'album', 'person', 'cursor'));
ALTER TABLE import_items RENAME CONSTRAINT ncimport_items_source_check TO import_items_source_check;
ALTER TABLE import_items RENAME CONSTRAINT ncimport_items_source_id_check TO import_items_source_id_check;

-- What a photo source says about each file it gave: the facts the file
-- itself may not carry, or that the person corrected there (Immich keeps
-- a corrected date, place, description and rating beside the original,
-- never in it). Keyed by the Hearth file, and gone with it; Photos' meta
-- stage lays these over what it reads from the file (internal/photos,
-- ApplyPhotoImport), so a rebuilt index gets them again.
--   taken_*: the instant, the wall-clock time where it was taken and the
--     offset between them (NULL: the source gave no date; the file's own
--     stands).
--   latitude, longitude: NULL when the source has no place.
--   favourite, archived: what the source says; fav_applied and
--     arch_applied what the import last set in Hearth (NULL: never), so a
--     rerun can tell a change made in Hearth (kept) from one made at the
--     source (followed).
--   live_video: the Live Photo's video (on the still's row).
--   stack, stack_primary: the source's stack and whether this is its
--     cover (stacks by hand are step 4's, which reads these).
--   people: the source's people on it, sorted, so a change is seen
--     without asking for its faces again.
CREATE TABLE photo_import_assets (
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    file_id       bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    source        text NOT NULL,
    source_asset  text NOT NULL,
    taken_at      timestamptz,
    taken_local   timestamp,
    tz_offset     smallint CHECK (tz_offset BETWEEN -1080 AND 1080),
    latitude      double precision,
    longitude     double precision,
    description   text NOT NULL DEFAULT '',
    rating        smallint NOT NULL DEFAULT 0 CHECK (rating BETWEEN 0 AND 5),
    favourite     boolean NOT NULL DEFAULT false,
    archived      boolean NOT NULL DEFAULT false,
    fav_applied   boolean,
    arch_applied  boolean,
    live_video    bigint REFERENCES fs_entries (id) ON DELETE SET NULL,
    stack         text NOT NULL DEFAULT '',
    stack_primary boolean NOT NULL DEFAULT false,
    people        text[] NOT NULL DEFAULT '{}',
    updated_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, file_id),
    UNIQUE (user_id, source, source_asset)
);
CREATE INDEX photo_import_assets_file ON photo_import_assets (file_id);
CREATE INDEX photo_import_assets_live ON photo_import_assets (live_video) WHERE live_video IS NOT NULL;

-- Albums as the source has them, for Photos' albums (step 4) to make into
-- its own: name, description, order, cover, and the members by file.
-- Who an album is shared with in the source is in the import's report
-- only; sharing in Hearth is set up by hand, never copied.
CREATE TABLE photo_import_albums (
    user_id      bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    source       text NOT NULL,
    album        text NOT NULL,
    name         text NOT NULL,
    description  text NOT NULL DEFAULT '',
    sort_order   text NOT NULL DEFAULT 'desc' CHECK (sort_order IN ('asc', 'desc')),
    cover        bigint REFERENCES fs_entries (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL,
    updated_at   timestamptz NOT NULL,
    PRIMARY KEY (user_id, source, album)
);
CREATE TABLE photo_import_album_assets (
    user_id  bigint NOT NULL,
    source   text NOT NULL,
    album    text NOT NULL,
    file_id  bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    position int NOT NULL,
    PRIMARY KEY (user_id, source, album, file_id),
    FOREIGN KEY (user_id, source, album) REFERENCES photo_import_albums (user_id, source, album) ON DELETE CASCADE
);
CREATE INDEX photo_import_album_assets_file ON photo_import_album_assets (file_id);

-- People and their faces as the source has them, for Photos' people
-- (step 7): names arrive named, and each box seeds Hearth's own grouping
-- (a face Hearth finds that overlaps an imported box takes its person).
-- The boxes are in the picture's pixels as the source measured it
-- (image_width x image_height).
CREATE TABLE photo_import_people (
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    source     text NOT NULL,
    person     text NOT NULL,
    name       text NOT NULL DEFAULT '',
    birth_date date,
    hidden     boolean NOT NULL DEFAULT false,
    favourite  boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (user_id, source, person)
);
CREATE TABLE photo_import_faces (
    user_id      bigint NOT NULL,
    file_id      bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    source       text NOT NULL,
    face         text NOT NULL,
    person       text NOT NULL,
    x1           int NOT NULL,
    y1           int NOT NULL,
    x2           int NOT NULL,
    y2           int NOT NULL,
    image_width  int NOT NULL,
    image_height int NOT NULL,
    PRIMARY KEY (user_id, file_id, face),
    FOREIGN KEY (user_id, source, person) REFERENCES photo_import_people (user_id, source, person) ON DELETE CASCADE
);

-- The nightly import (internal/photoimport, nightly.go): a source an
-- admin set up for one account. No row, no nightly: it is off until one
-- is made (`hearth import immich nightly`). The key is sealed with
-- Hearth's master key (internal/secretbox), bound to the row's account
-- and address. last_* say how the latest run went (for the admin and the
-- next run's choice of time).
CREATE TABLE photo_import_sources (
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    importer      text NOT NULL CHECK (importer IN ('immich')),
    url           text NOT NULL CHECK (length(url) BETWEEN 1 AND 2000),
    key_sealed    bytea NOT NULL,
    albums        boolean NOT NULL,
    people        boolean NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_started  timestamptz,
    last_finished timestamptz,
    last_error    text NOT NULL DEFAULT '',
    last_report   jsonb,
    PRIMARY KEY (user_id, importer)
);

-- +goose Down
DROP TABLE photo_import_sources, photo_import_faces, photo_import_people, photo_import_album_assets, photo_import_albums,
    photo_import_assets;
DELETE FROM import_items WHERE importer <> 'nextcloud' OR kind IN ('asset', 'album', 'person', 'cursor');
ALTER TABLE import_items DROP CONSTRAINT import_items_pkey;
ALTER TABLE import_items DROP COLUMN importer;
ALTER TABLE import_items ADD CONSTRAINT ncimport_items_pkey PRIMARY KEY (user_id, source, kind, source_id);
ALTER TABLE import_items DROP CONSTRAINT import_items_kind_check;
ALTER TABLE import_items ADD CONSTRAINT ncimport_items_kind_check CHECK (kind IN ('calendar', 'event', 'subscription',
    'addressbook', 'contact', 'notebook', 'note', 'folder', 'file'));
ALTER TABLE import_items RENAME CONSTRAINT import_items_user_id_fkey TO ncimport_items_user_id_fkey;
ALTER TABLE import_items RENAME CONSTRAINT import_items_source_check TO ncimport_items_source_check;
ALTER TABLE import_items RENAME CONSTRAINT import_items_source_id_check TO ncimport_items_source_id_check;
ALTER TABLE import_items RENAME TO ncimport_items;
