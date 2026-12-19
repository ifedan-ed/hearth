-- +goose Up
-- A timestamp cannot identify an approved version after history is thinned.
-- Keep the content identity independently of later pending/rejected writes.
CREATE TABLE space_approved_files (
    file_id bigint PRIMARY KEY REFERENCES space_doc_meta(file_id) ON DELETE CASCADE,
    etag text NOT NULL,
    content_hash bytea
);

-- +goose StatementBegin
CREATE FUNCTION remember_space_approval() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO space_approved_files (file_id, etag, content_hash)
    SELECT id, etag, content_hash FROM fs_entries WHERE id = NEW.file_id
    ON CONFLICT (file_id) DO UPDATE SET etag = EXCLUDED.etag, content_hash = EXCLUDED.content_hash;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER remember_space_approval AFTER INSERT OR UPDATE OF approval ON space_doc_meta
    FOR EACH ROW WHEN (NEW.approval = 'approved') EXECUTE FUNCTION remember_space_approval();

-- Existing pending replacements cannot be identified safely by time alone.
-- They require a new decision rather than guessing which draft to serve.
INSERT INTO space_approved_files (file_id, etag, content_hash)
SELECT e.id, e.etag, e.content_hash FROM fs_entries e JOIN space_doc_meta m ON m.file_id = e.id
WHERE m.approval = 'approved' ON CONFLICT DO NOTHING;

-- +goose Down
DROP TRIGGER remember_space_approval ON space_doc_meta;
DROP FUNCTION remember_space_approval();
DROP TABLE space_approved_files;
