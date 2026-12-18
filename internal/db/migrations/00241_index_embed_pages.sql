-- +goose Up
ALTER TABLE index_settings ADD COLUMN embed_pages integer NOT NULL DEFAULT 200
    CHECK (embed_pages BETWEEN 1 AND 20000);

-- +goose Down
ALTER TABLE index_settings DROP COLUMN embed_pages;
