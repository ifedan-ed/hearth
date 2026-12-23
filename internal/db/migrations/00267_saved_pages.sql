-- +goose Up
-- Saved pages (internal/savedpages): a person's own page archive
-- (ArchiveBox), browsed live from Files. Only the connection is kept here,
-- nothing of the archive's pages. New tables: the previous release neither
-- reads nor writes them. (Immich's table holds one row a person, for
-- Immich.)

-- The archive the administrators offer: its address as people open it, and
-- where this server reaches it ('': the same), which alone may be on a
-- private network.
CREATE TABLE saved_pages_settings (
    one        boolean PRIMARY KEY DEFAULT true CHECK (one),
    url        text NOT NULL,
    server_url text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE saved_pages_connections (
    user_id     bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    url         text NOT NULL,
    -- The offered archive's server address as it was when the person
    -- connected: their key goes nowhere else, also when the administrators
    -- change it later.
    server_url  text NOT NULL DEFAULT '',
    -- The API key, sealed with the master key (internal/secretbox).
    key         bytea NOT NULL,
    -- When the key ends, as the archive last said; NULL: never, or not known.
    key_expires timestamptz,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE saved_pages_connections;
DROP TABLE saved_pages_settings;
