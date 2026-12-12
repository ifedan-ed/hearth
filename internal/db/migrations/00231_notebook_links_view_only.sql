-- +goose Up
-- Links to a notebook or a section view only (internal/shares
-- notebooklinks.go; Maintainer, 2026-12-12): a link's page cannot edit
-- notes, and an upload through it landed as a loose file Notes does not
-- show. The links and mailed links made before, on a folder straight
-- under one's /Notebooks (a notebook) or one level below it (a section,
-- not _resources or a hidden folder), are lowered to reading. A link
-- that could only upload (permissions 4) is left: it shows nothing, and
-- opening it is refused from now on. Shares with people, groups, teams
-- and other servers keep their rights.
UPDATE shares s SET permissions = 1
FROM fs_entries e
WHERE e.id = s.file_id
  AND s.share_type IN ('link', 'email')
  AND s.permissions <> 1
  AND (s.permissions & 1) = 1
  AND e.is_dir
  AND e.storage_key LIKE 'home:%'
  AND (e.path ~ '^Notebooks/[^/]+$'
    OR (e.path ~ '^Notebooks/[^/]+/[^/]+$' AND split_part(e.path, '/', 3) <> '_resources' AND split_part(e.path, '/', 3) NOT LIKE '.%'));

-- +goose Down
-- The rights taken are not kept: going down leaves the links view only.
SELECT 1;
