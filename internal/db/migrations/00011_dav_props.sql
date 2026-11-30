-- +goose Up
-- WebDAV "dead" properties: what clients store on files with PROPPATCH
-- (anything not Hearth's own). Hung on the file's id, so they move with it.
-- value is the property's XML content as sent, with the namespace
-- declarations it needs (xmlns).
CREATE TABLE dav_props (
    file_id bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    ns      text NOT NULL,
    name    text NOT NULL,
    xmlns   text NOT NULL DEFAULT '',
    value   text NOT NULL CHECK (length(value) <= 65536),
    PRIMARY KEY (file_id, ns, name)
);

-- +goose Down
DROP TABLE dav_props;
