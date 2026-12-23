-- The newest PDFs, documents or pictures of a storage, whatever else
-- arrived after them: Home's chips and "Recent PDFs" chose among the last
-- few files changed, and a phone's photos pushed every document out.

-- +goose Up
-- The kinds people ask for, from a file's type; NULL for the rest. The
-- index's expression, so a change of it is a new function and a new index.
CREATE FUNCTION file_kind(mime text) RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
SELECT CASE
    WHEN mime LIKE 'image/%' THEN 'picture'
    WHEN mime = 'application/pdf' THEN 'pdf'
    WHEN mime LIKE 'text/%' OR mime ~ 'word|document|sheet|ms-excel|presentation|powerpoint|rtf' THEN 'document'
END
$$;
CREATE INDEX fs_entries_recent_kind ON fs_entries (storage_key, file_kind(mime), mtime DESC) WHERE NOT is_dir;

-- +goose Down
DROP INDEX fs_entries_recent_kind;
DROP FUNCTION file_kind(text);
