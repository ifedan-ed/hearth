-- +goose Up
-- File content decisions refer to what the requester submitted. Older
-- requests have no trustworthy revision. An owner may review the current
-- document directly in its library instead.
-- A request made on an unpublished item keeps its draft version until
-- that exact version is published. A vote or withdrawal alone never
-- publishes the title, message or responses. Existing history is retained.
ALTER TABLE space_approvals ADD COLUMN file_etag text, ADD COLUMN draft_version integer;

-- The existing GIN covers pending requests only. Keep the recent
-- decisions branch bounded by its 30-day window.
CREATE INDEX space_approvals_recent ON space_approvals (created_at DESC)
    WHERE status <> 'pending';

-- Both the badge and the inbox need the target's current scope. An old
-- assignment must not resurrect a removed file, a private item or a draft.
-- This is a plain view. There is no separate permission cache to refresh.
CREATE VIEW space_approval_targets AS
SELECT a.id AS approval_id,
       coalesce(p.scope_id, l.scope_id, r.scope_id, t.scope_id, s.scope_id) AS scope_id,
       r.created_by AS row_author, coalesce(t.item_read='own',false)::boolean AS own_only,
       coalesce(a.target <> 'file' OR (NOT e.is_dir AND a.file_etag = e.etag),false)::boolean AS file_current,
       CASE a.target
           WHEN 'page' THEN p.pub_content IS NOT NULL
           -- An older published row is enough to browse past approvals.
           -- A pending request discusses the current values, including
           -- its title. Match tables.CurrentReadable for that revision.
           WHEN 'item' THEN a.draft_version IS NULL AND (r.approval IS NULL OR r.approval = 'approved'
                OR (NOT t.content_approval AND r.approved_values IS NULL)
                OR (a.status <> 'pending' AND r.approved_values IS NOT NULL))
           WHEN 'file' THEN NOT l.content_approval OR e.is_dir OR
               (m.file_id IS NOT NULL AND (m.approval='approved' OR m.approved_at IS NOT NULL)
                AND (f.etag=e.etag OR f.content_hash=e.content_hash OR
                     ((a.purpose <> 'signoff' OR a.status <> 'pending') AND EXISTS (
                         SELECT 1 FROM file_versions h WHERE h.file_id=e.id AND h.content_hash=f.content_hash))))
       END::boolean AS published,
       coalesce(e.path, '') AS file_path, coalesce(e.name, '') AS file_name
FROM space_approvals a
JOIN spaces s ON s.id=a.space_id
LEFT JOIN space_pages p ON a.target='page' AND p.id=a.target_id AND p.space_id=s.id AND p.deleted_at IS NULL
LEFT JOIN space_libraries l ON a.target='file' AND l.id=a.container_id AND l.space_id=s.id
LEFT JOIN fs_entries e ON e.id=a.target_id AND e.storage_key=l.storage_key
LEFT JOIN space_doc_meta m ON m.file_id=e.id AND m.library_id=l.id
LEFT JOIN space_approved_files f ON f.file_id=m.file_id
LEFT JOIN tbl_tables t ON a.target='item' AND t.id=a.container_id AND t.space_id=s.id
LEFT JOIN tbl_rows r ON r.table_id=t.id AND r.id=a.target_id
WHERE coalesce(p.id,e.id,r.id) IS NOT NULL;

-- +goose Down
DROP VIEW space_approval_targets;
DROP INDEX space_approvals_recent;
ALTER TABLE space_approvals DROP COLUMN draft_version, DROP COLUMN file_etag;
