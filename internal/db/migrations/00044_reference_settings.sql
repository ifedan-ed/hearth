-- +goose Up
-- A person's own settings for References: their NCBI API key, sealed with
-- the master key (internal/secretbox, as Office's Zotero key), used for
-- their PubMed lookups instead of the deployment's (decisions.md, "a
-- person's own NCBI key"). Gone with the account.
CREATE TABLE ref_user_settings (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    ncbi_key   bytea,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE ref_user_settings;
