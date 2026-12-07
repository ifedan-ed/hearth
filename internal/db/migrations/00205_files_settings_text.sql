-- +goose Up
-- Settings files (.ini, .conf, .gitignore and the like) are typed
-- text/plain from now on (internal/files files.go extraTypes), so Files'
-- viewer shows and edits them. A file's type is kept when it is stored,
-- so the ones stored before were application/octet-stream and would stay
-- so until next written: they take the new type here. Only the type
-- changes (no etag or change number), so sync clients fetch nothing; the
-- previous release reads any type and never relies on these being
-- octet-stream.
UPDATE fs_entries SET mime = 'text/plain'
WHERE NOT is_dir AND mime = 'application/octet-stream'
  AND (lower(name) ~ '\.(ini|conf|cfg|cnf|properties|env|editorconfig|gitignore|gitattributes|dockerignore)$');

-- +goose Down
-- Nothing to undo: text/plain is right for these files under either release.
SELECT 1;
