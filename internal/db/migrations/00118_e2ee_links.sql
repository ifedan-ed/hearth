-- +goose Up
-- End-to-end public links (docs/encryption.md, "Public links (end to
-- end)"; decisions.md, "End-to-end public links"). The key that opens a
-- link travels in its address's fragment and never comes here: a row
-- holds the sealed manifest (what the link shows, with each file's key,
-- sealed under the link key), the verifier (SHA-256 of the access proof
-- derived from that key), the keep (the link's secrets sealed under the
-- folder key of generation gen, for the folder's members) and the
-- link's options. A new generation of the folder deletes the rows of
-- older ones (UpdateCryptMetadata).
CREATE TABLE e2ee_links (
    id          bigserial PRIMARY KEY,
    token       text NOT NULL UNIQUE,
    -- The end-to-end folder (its metadata's entry) and the linked item
    -- inside it, or the folder itself.
    folder_id   bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    entry_id    bigint NOT NULL REFERENCES fs_entries (id) ON DELETE CASCADE,
    gen         bigint NOT NULL,
    is_dir      boolean NOT NULL,
    -- The password's Argon2id salt; NULL: no password.
    salt        bytea,
    verifier    bytea NOT NULL,
    manifest    bytea NOT NULL,
    keep        bytea NOT NULL,
    download    boolean NOT NULL,
    expires_at  timestamptz,
    created_by  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (octet_length(verifier) = 32),
    CHECK (salt IS NULL OR octet_length(salt) = 16)
);
CREATE INDEX e2ee_links_folder ON e2ee_links (folder_id, gen);
CREATE INDEX e2ee_links_entry ON e2ee_links (entry_id);
CREATE INDEX e2ee_links_created_by ON e2ee_links (created_by);

-- +goose Down
DROP TABLE e2ee_links;
