-- Spaces (internal/spaces, docs/spaces.md).

-- ------------------------------------------------------------ permissions --

-- The scopes and grants themselves are internal/acl's (queries/acl.sql);
-- these are the questions Spaces asks of them.

-- A new space's scope is made before the space; this ties it to the space.
-- name: SetScopeSpace :execrows
UPDATE acl_scopes SET space_id = $2 WHERE id = $1;

-- A person's level in every scope of a space that grants them one: by name,
-- through a group or team, as a team's owner or admin, or as everyone
-- (not guests). One query answers every permission question about a space.
-- name: SpaceScopeLevels :many
SELECT g.scope_id, max(g.level)::smallint AS level
FROM acl_grants g JOIN acl_scopes sc ON sc.id = g.scope_id
WHERE sc.space_id = sqlc.arg(space_id)::bigint AND (
       (g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint)
    OR (g.kind = 'everyone' AND NOT sqlc.arg(guest)::boolean)
    OR (g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team_admins' AND g.principal_id IN (
            SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint AND role IN ('owner', 'admin'))))
GROUP BY g.scope_id;

-- Every scope, of any space, that gives a person at least min_level: for
-- lists across spaces (my spaces, the news feed).
-- name: ScopesOfUser :many
SELECT g.scope_id, max(g.level)::smallint AS level
FROM acl_grants g
WHERE ((g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint)
    OR (g.kind = 'everyone' AND NOT sqlc.arg(guest)::boolean)
    OR (g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team_admins' AND g.principal_id IN (
            SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint AND role IN ('owner', 'admin'))))
GROUP BY g.scope_id;

-- Whether Spaces belongs in a person's app menu: they are in a team that
-- has a space, or a space's own scope names them, a group or a team of
-- theirs (not "everyone": the intranet alone does not make Spaces an app).
-- name: HasSpacesApp :one
SELECT COALESCE(EXISTS (SELECT 1 FROM team_members m JOIN spaces s ON s.team_id = m.team_id WHERE m.user_id = sqlc.arg(user_id)::bigint)
    OR EXISTS (SELECT 1 FROM acl_grants g JOIN spaces s ON s.scope_id = g.scope_id
               WHERE (g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint)
                  OR (g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
                  OR (g.kind IN ('team', 'team_admins') AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint))), false)::boolean AS has;

-- ------------------------------------------------------------------ spaces --

-- name: CreateSpace :one
INSERT INTO spaces (team_id, kind, template, slug, title, description, scope_id, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *;

-- name: GetSpace :one
SELECT * FROM spaces WHERE id = $1;

-- name: GetSpaceBySlug :one
SELECT * FROM spaces WHERE slug = $1;

-- name: SpaceOfTeam :one
SELECT * FROM spaces WHERE team_id = $1;

-- name: SlugTaken :one
SELECT EXISTS (SELECT 1 FROM spaces WHERE slug = $1);

-- name: UpdateSpace :exec
UPDATE spaces SET title = $2, description = $3, nav = $4, page_approval = $5, is_hub = $6, hub_id = $7,
    members_share = $8 WHERE id = $1;

-- name: SetSpaceHome :exec
UPDATE spaces SET home_page_id = $2 WHERE id = $1;

-- name: DeleteSpace :exec
DELETE FROM spaces WHERE id = $1;

-- Spaces whose own scope is among the given ones, with their team's name
-- and hub's title.
-- name: SpacesByScopes :many
SELECT s.*, COALESCE(t.name, '')::text AS team_name, COALESCE(h.title, '')::text AS hub_title
FROM spaces s LEFT JOIN teams t ON t.id = s.team_id LEFT JOIN spaces h ON h.id = s.hub_id
WHERE s.scope_id = ANY(sqlc.arg(scopes)::bigint[])
ORDER BY lower(s.title);

-- name: HubSpaces :many
SELECT * FROM spaces WHERE hub_id = $1 ORDER BY lower(title);

-- name: TeamsWithoutSpace :many
SELECT t.id, t.name, t.description, t.created_by FROM teams t
WHERE NOT EXISTS (SELECT 1 FROM spaces s WHERE s.team_id = t.id) ORDER BY t.id;

-- name: SpaceCounts :one
SELECT (SELECT count(*) FROM space_pages p WHERE p.space_id = $1)::bigint AS pages,
       (SELECT count(*) FROM space_libraries l WHERE l.space_id = $1)::bigint AS libraries,
       (SELECT count(*) FROM tbl_tables x WHERE x.space_id = $1)::bigint AS lists;

-- ------------------------------------------------------------------ pages --

-- name: CreatePage :one
INSERT INTO space_pages (space_id, kind, parent_id, slug, title, content, draft_text, created_by, modified_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8) RETURNING *;

-- name: GetPage :one
SELECT * FROM space_pages WHERE id = $1 AND space_id = $2;

-- name: GetPageBySlug :one
SELECT * FROM space_pages WHERE space_id = $1 AND slug = $2;

-- name: PageSlugTaken :one
SELECT EXISTS (SELECT 1 FROM space_pages WHERE space_id = $1 AND slug = $2);

-- name: ListPages :many
SELECT id, space_id, kind, parent_id, slug, title, state, major, minor, pub_title, published_at, scope_id,
       created_by, created_at, modified_by, modified_at,
       (pub_content IS NOT NULL)::boolean AS has_published
FROM space_pages WHERE space_id = $1 AND (sqlc.arg(kind)::text = '' OR kind = sqlc.arg(kind)::text)
ORDER BY CASE WHEN kind = 'news' THEN 0 ELSE 1 END, COALESCE(published_at, modified_at) DESC, lower(title);

-- name: SaveDraft :one
UPDATE space_pages SET title = $3, content = $4, draft_text = $5, parent_id = $6, state = 'draft',
       major = $7, minor = $8, modified_by = $9, modified_at = now()
WHERE id = $1 AND space_id = $2 RETURNING *;

-- name: SetPageState :exec
UPDATE space_pages SET state = $3 WHERE id = $1 AND space_id = $2;

-- name: PublishPage :one
UPDATE space_pages SET state = 'published', major = $3, minor = 0, pub_title = title, pub_content = content,
       pub_text = draft_text, published_at = COALESCE(CASE WHEN kind = 'news' THEN published_at END, now()),
       published_by = $4, modified_at = now()
WHERE id = $1 AND space_id = $2 RETURNING *;

-- name: SetPageScope :exec
UPDATE space_pages SET scope_id = $3 WHERE id = $1 AND space_id = $2;

-- name: DeletePage :exec
DELETE FROM space_pages WHERE id = $1 AND space_id = $2;

-- name: AddPageVersion :exec
INSERT INTO space_page_versions (page_id, major, minor, title, content, published, author_id, comment)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: PageVersions :many
SELECT v.major, v.minor, v.title, v.published, v.comment, v.created_at,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS author
FROM space_page_versions v LEFT JOIN users u ON u.id = v.author_id
WHERE v.page_id = $1 ORDER BY v.major DESC, v.minor DESC;

-- name: PageVersion :one
SELECT * FROM space_page_versions WHERE page_id = $1 AND major = $2 AND minor = $3;

-- Published news of the spaces (and page scopes) a person may read,
-- newest first.
-- name: NewsFeed :many
SELECT p.id, p.space_id, p.slug, p.pub_title, p.pub_text, p.pub_content, p.published_at,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS author,
       s.title AS space_title, s.slug AS space_slug
FROM space_pages p JOIN spaces s ON s.id = p.space_id LEFT JOIN users u ON u.id = p.published_by
WHERE p.kind = 'news' AND p.pub_content IS NOT NULL
  AND (sqlc.arg(only_spaces)::bigint[] = '{}' OR p.space_id = ANY(sqlc.arg(only_spaces)::bigint[]))
  AND COALESCE(p.scope_id, s.scope_id) = ANY(sqlc.arg(scopes)::bigint[])
ORDER BY p.published_at DESC LIMIT sqlc.arg(lim);

-- Wiki pages whose text names a title as a [[link]].
-- name: WikiBacklinks :many
SELECT id, slug, title, scope_id FROM space_pages
WHERE space_id = $1 AND kind = 'wiki' AND id <> $2 AND position(lower('[[' || sqlc.arg(title)::text || ']]') in lower(draft_text)) > 0
ORDER BY lower(title);

-- name: SearchPages :many
SELECT id, kind, slug, title, pub_title, scope_id, (pub_content IS NOT NULL)::boolean AS has_published,
       left(CASE WHEN sqlc.arg(editor)::boolean THEN draft_text ELSE pub_text END, 200)::text AS snippet
FROM space_pages
WHERE space_id = sqlc.arg(space_id)::bigint AND (
    CASE WHEN sqlc.arg(editor)::boolean THEN lower(title) || ' ' || lower(draft_text)
         ELSE lower(COALESCE(pub_title, '')) || ' ' || lower(pub_text) END) LIKE '%' || sqlc.arg(q)::text || '%'
ORDER BY modified_at DESC LIMIT 30;

-- -------------------------------------------------------------- libraries --

-- name: CreateLibrary :one
INSERT INTO space_libraries (space_id, title, description, require_checkout, content_approval, show_in_files, retention_days)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: GetLibrary :one
SELECT * FROM space_libraries WHERE id = $1 AND space_id = $2;

-- name: LibraryByID :one
SELECT l.*, s.title AS space_title, s.scope_id AS space_scope_id
FROM space_libraries l JOIN spaces s ON s.id = l.space_id WHERE l.id = $1;

-- A library by its storage key ("lib:3", or "tf:2" for one that was a
-- team folder): for the files system's hooks, quota and audience.
-- name: LibraryByKey :one
SELECT l.*, s.title AS space_title, s.scope_id AS space_scope_id
FROM space_libraries l JOIN spaces s ON s.id = l.space_id WHERE l.storage_key = $1;

-- name: LibrariesOfSpaces :many
SELECT * FROM space_libraries WHERE space_id = ANY(sqlc.arg(spaces)::bigint[]) ORDER BY space_id, id;

-- name: ListLibraries :many
SELECT * FROM space_libraries WHERE space_id = $1 ORDER BY id;

-- name: UpdateLibrary :exec
UPDATE space_libraries SET title = $3, description = $4, require_checkout = $5, content_approval = $6,
       show_in_files = $7, retention_days = $8, hold = $9
WHERE id = $1 AND space_id = $2;

-- name: SetLibraryScope :exec
UPDATE space_libraries SET scope_id = $3 WHERE id = $1 AND space_id = $2;

-- name: DeleteLibrary :exec
DELETE FROM space_libraries WHERE id = $1 AND space_id = $2;

-- Libraries shown in Files, with what a person may do in each: every
-- library of a space whose (or whose own) scope is among theirs.
-- name: FilesLibraries :many
SELECT l.id, l.title, l.scope_id, l.storage_key, l.quota_bytes, l.content_approval, s.id AS space_id, s.title AS space_title,
       s.scope_id AS space_scope_id, s.members_share,
       (SELECT min(x.id) FROM space_libraries x WHERE x.space_id = s.id)::bigint AS first_id
FROM space_libraries l JOIN spaces s ON s.id = l.space_id
WHERE l.show_in_files AND COALESCE(l.scope_id, s.scope_id) = ANY(sqlc.arg(scopes)::bigint[])
ORDER BY lower(s.title), l.id;

-- Storage keys of libraries that no longer exist (their space or team was
-- deleted), so their files can be removed: "lib:" storages, and the
-- "tf:" storages of libraries that were team folders.
-- name: OrphanLibraryKeys :many
SELECT DISTINCT e.storage_key FROM fs_entries e
WHERE (e.storage_key LIKE 'lib:%' OR e.storage_key LIKE 'tf:%') AND e.path = ''
  AND NOT EXISTS (SELECT 1 FROM space_libraries l WHERE l.storage_key = e.storage_key);

-- name: DocMeta :many
SELECT m.*, COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS checked_out_name
FROM space_doc_meta m LEFT JOIN users u ON u.id = m.checked_out_by
WHERE m.file_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: DocMetaOne :one
SELECT * FROM space_doc_meta WHERE file_id = $1;

-- name: EnsureDocMeta :one
INSERT INTO space_doc_meta (file_id, library_id) VALUES ($1, $2)
ON CONFLICT (file_id) DO UPDATE SET library_id = EXCLUDED.library_id
RETURNING *;

-- name: SetDocValues :exec
UPDATE space_doc_meta SET data = $2 WHERE file_id = $1;

-- name: CheckOutDoc :exec
UPDATE space_doc_meta SET checked_out_by = $2, checked_out_at = now(), checkout_etag = $3 WHERE file_id = $1;

-- name: CheckInDoc :exec
UPDATE space_doc_meta SET checked_out_by = NULL, checked_out_at = NULL, checkout_etag = NULL, checkin_comment = $2 WHERE file_id = $1;

-- name: SetDocApproval :exec
UPDATE space_doc_meta SET approval = sqlc.narg(approval), approval_comment = sqlc.arg(approval_comment),
       approved_at = CASE WHEN sqlc.narg(approval)::text = 'approved' THEN now() ELSE approved_at END
WHERE file_id = sqlc.arg(file_id);

-- name: SetDocHold :exec
UPDATE space_doc_meta SET hold = $2 WHERE file_id = $1;

-- Holds and check-outs on anything at or below a path, for a folder's
-- delete or move.
-- name: DocMetaUnder :many
SELECT m.file_id, m.hold, m.checked_out_by, m.added_at FROM space_doc_meta m JOIN fs_entries e ON e.id = m.file_id
WHERE e.storage_key = sqlc.arg(storage_key)::text
  AND (e.path = sqlc.arg(path)::text OR starts_with(e.path, sqlc.arg(path)::text || '/'));

-- name: SearchLibraryFiles :many
SELECT e.id, e.storage_key, e.path, e.name, e.is_dir, e.mtime FROM fs_entries e
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND lower(e.name) LIKE '%' || sqlc.arg(q)::text || '%' AND e.path <> ''
ORDER BY e.mtime DESC LIMIT 30;

-- -------------------------------------------- a library's columns and views --
-- A table's are in tables.sql; both take ids from Tables' sequences, so an
-- id names one column or view of either.

-- name: CreateColumn :one
INSERT INTO space_columns (library_id, key, title, kind, required, settings, position)
VALUES ($1, $2, $3, $4, $5, $6, (SELECT COALESCE(max(position), 0) + 1 FROM space_columns c WHERE c.library_id = $1))
RETURNING *;

-- name: GetColumn :one
SELECT * FROM space_columns WHERE id = $1;

-- name: ListColumns :many
SELECT * FROM space_columns WHERE library_id = $1 ORDER BY position, id;

-- name: UpdateColumn :exec
UPDATE space_columns SET title = $2, required = $3, settings = $4, position = $5 WHERE id = $1;

-- name: DeleteColumn :exec
DELETE FROM space_columns WHERE id = $1;

-- name: CreateView :one
INSERT INTO space_views (library_id, title, columns, filters, sort, group_by, is_default, position)
VALUES ($1, $2, $3, $4, $5, $6, $7, (SELECT COALESCE(max(position), 0) + 1 FROM space_views v WHERE v.library_id = $1))
RETURNING *;

-- name: GetView :one
SELECT * FROM space_views WHERE id = $1;

-- name: ListViews :many
SELECT * FROM space_views WHERE library_id = $1 ORDER BY position, id;

-- name: UpdateView :exec
UPDATE space_views SET title = $2, columns = $3, filters = $4, sort = $5, group_by = $6, is_default = $7 WHERE id = $1;

-- name: ClearDefaultView :exec
UPDATE space_views SET is_default = false WHERE id <> $1 AND library_id = $2;

-- name: DeleteView :exec
DELETE FROM space_views WHERE id = $1;

-- name: ColumnKeyTaken :one
SELECT EXISTS (SELECT 1 FROM space_columns WHERE key = sqlc.arg(key)::text AND library_id = $1);

-- A new column shows in the default view, as SharePoint's "Add to default
-- view".
-- name: AddColumnToDefaultView :exec
UPDATE space_views SET columns = array_append(columns, sqlc.arg(key)::text)
WHERE is_default AND NOT (sqlc.arg(key)::text = ANY(columns)) AND library_id = $1;

-- A deleted column leaves every view of its library: shown columns,
-- filters, sort and grouping.
-- name: RemoveColumnFromViews :exec
UPDATE space_views SET columns = array_remove(columns, sqlc.arg(key)::text),
       filters = COALESCE((SELECT jsonb_agg(f) FROM jsonb_array_elements(filters) f WHERE f->>'column' <> sqlc.arg(key)::text), '[]'),
       sort = COALESCE((SELECT jsonb_agg(x) FROM jsonb_array_elements(sort) x WHERE x->>'column' <> sqlc.arg(key)::text), '[]'),
       group_by = CASE WHEN group_by = sqlc.arg(key)::text THEN '' ELSE group_by END
WHERE library_id = $1;

-- -------------------------------------------------------------- approvals --

-- name: CreateApproval :one
INSERT INTO space_approvals (space_id, target, purpose, target_id, container_id, title, message, requested_by, approvers, mode, due_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING *;

-- name: GetApproval :one
SELECT * FROM space_approvals WHERE id = $1;

-- name: PendingApprovalFor :one
SELECT * FROM space_approvals WHERE target = $1 AND target_id = $2 AND purpose = $3 AND status = 'pending'
ORDER BY id DESC LIMIT 1;

-- name: SetApprovalStatus :exec
UPDATE space_approvals SET status = $2, decided_at = CASE WHEN $2 = 'pending' THEN NULL ELSE now() END WHERE id = $1;

-- name: AddApprovalResponse :exec
INSERT INTO space_approval_responses (approval_id, user_id, decision, comment) VALUES ($1, $2, $3, $4)
ON CONFLICT (approval_id, user_id) DO UPDATE SET decision = EXCLUDED.decision, comment = EXCLUDED.comment, at = now();

-- name: ApprovalResponses :many
SELECT r.user_id, r.decision, r.comment, r.at, COALESCE(NULLIF(u.display_name, ''), u.username)::text AS name
FROM space_approval_responses r JOIN users u ON u.id = r.user_id WHERE r.approval_id = $1 ORDER BY r.at;

-- Approvals a person is asked for or asked for themselves, newest first.
-- name: MyApprovals :many
SELECT a.*, s.title AS space_title, s.slug AS space_slug,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS requester,
       EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = sqlc.arg(user_id)::bigint)::boolean AS answered
FROM space_approvals a JOIN spaces s ON s.id = a.space_id LEFT JOIN users u ON u.id = a.requested_by
WHERE (sqlc.arg(user_id)::bigint = ANY(a.approvers) OR a.requested_by = sqlc.arg(user_id)::bigint)
  AND (a.status = 'pending' OR a.created_at > now() - interval '30 days')
ORDER BY (a.status = 'pending') DESC, a.id DESC LIMIT 200;

-- name: CountMyPendingApprovals :one
SELECT count(*) FROM space_approvals a
WHERE a.status = 'pending' AND sqlc.arg(user_id)::bigint = ANY(a.approvers)
  AND NOT EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = sqlc.arg(user_id)::bigint);

-- name: CancelApprovalsFor :exec
UPDATE space_approvals SET status = 'cancelled', decided_at = now()
WHERE target = $1 AND target_id = $2 AND status = 'pending';

-- ----------------------------------------------------------------- alerts --

-- name: SetAlert :exec
INSERT INTO space_alerts (user_id, list_id, library_id, frequency) VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: UpdateAlertFrequency :exec
UPDATE space_alerts SET frequency = $4
WHERE user_id = $1 AND list_id IS NOT DISTINCT FROM $2 AND library_id IS NOT DISTINCT FROM $3;

-- name: DeleteAlert :exec
DELETE FROM space_alerts WHERE user_id = $1 AND list_id IS NOT DISTINCT FROM $2 AND library_id IS NOT DISTINCT FROM $3;

-- name: MyAlerts :many
SELECT a.* FROM space_alerts a
LEFT JOIN tbl_tables l ON l.id = a.list_id LEFT JOIN space_libraries b ON b.id = a.library_id
WHERE a.user_id = $1 AND COALESCE(l.space_id, b.space_id) = $2;

-- name: AlertsFor :many
SELECT * FROM space_alerts WHERE list_id IS NOT DISTINCT FROM $1 AND library_id IS NOT DISTINCT FROM $2;

-- name: QueueAlert :exec
UPDATE space_alerts SET pending = (pending || sqlc.arg(line)::text)[greatest(1, cardinality(pending) - 98):] WHERE id = $1;

-- name: DueDigests :many
SELECT * FROM space_alerts WHERE frequency = 'daily' AND cardinality(pending) > 0;

-- name: ClearAlert :exec
UPDATE space_alerts SET pending = '{}' WHERE id = $1;

-- ---------------------------------------------------------------- helpers --

-- name: ActiveUserIDs :many
SELECT id FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND disabled_at IS NULL;

-- name: UserNames :many
SELECT id, COALESCE(NULLIF(display_name, ''), username)::text AS name FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- name: DropDocValue :exec
UPDATE space_doc_meta SET data = data - sqlc.arg(key)::text WHERE library_id = $1;

-- name: GetAlert :one
SELECT * FROM space_alerts WHERE id = $1;

-- ---------------------------------------------------- the content index --

-- The spaces in which a person is granted anything at all (the space's own
-- scope, or a page's, list's or library's): where their search may look
-- (internal/index/spacesrc; each hit is then judged by PagesShown).
-- name: ReachableSpaceIDs :many
SELECT DISTINCT sc.space_id::bigint AS space_id
FROM acl_grants g JOIN acl_scopes sc ON sc.id = g.scope_id
WHERE sc.space_id IS NOT NULL AND (
       (g.kind = 'user' AND g.principal_id = sqlc.arg(user_id)::bigint)
    OR (g.kind = 'everyone' AND NOT sqlc.arg(guest)::boolean)
    OR (g.kind = 'group' AND g.principal_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team' AND g.principal_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (g.kind = 'team_admins' AND g.principal_id IN (
            SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint AND role IN ('owner', 'admin'))));

-- Pages as readers see them (published title and text), with their space:
-- what the content index stores and what a search shows of a hit.
-- name: PublishedPages :many
SELECT p.id, p.space_id, p.kind, p.pub_title, p.pub_text, p.published_at, p.modified_at, p.major, p.scope_id,
       s.slug AS space_slug, s.title AS space_title, s.scope_id AS space_scope
FROM space_pages p JOIN spaces s ON s.id = p.space_id
WHERE p.id = ANY(sqlc.arg(ids)::bigint[]) AND p.pub_content IS NOT NULL;

-- ----------------------------------------------- Administration, Spaces --

-- Every space with its team's name and the names of its managers (Can
-- manage on its own scope): people, and a team's owners and admins.
-- name: AdminSpaces :many
SELECT s.id, s.slug, s.title, COALESCE(t.name, '')::text AS team_name,
       -- A grant whose person or team is gone names nobody: left out.
       COALESCE(array_remove(ARRAY(
           SELECT CASE g.kind
               WHEN 'user' THEN (SELECT COALESCE(NULLIF(u.display_name, ''), u.username) FROM users u WHERE u.id = g.principal_id)
               WHEN 'team_admins' THEN (SELECT tt.name || ' owners' FROM teams tt WHERE tt.id = g.principal_id)
               WHEN 'team' THEN (SELECT tt.name FROM teams tt WHERE tt.id = g.principal_id)
               WHEN 'group' THEN (SELECT gr.name FROM groups gr WHERE gr.id = g.principal_id)
               ELSE 'Everyone' END
           FROM acl_grants g WHERE g.scope_id = s.scope_id AND g.level = 3
           ORDER BY g.kind, g.principal_id), NULL), '{}')::text[] AS managers
FROM spaces s LEFT JOIN teams t ON t.id = s.team_id
ORDER BY lower(s.title), s.id;

-- Every library with its size (its storage's root entry) and quota.
-- name: AdminLibraries :many
SELECT l.id, l.space_id, l.title, l.quota_bytes, COALESCE(e.size, 0)::bigint AS used
FROM space_libraries l LEFT JOIN fs_entries e ON e.storage_key = l.storage_key AND e.path = ''
ORDER BY l.space_id, l.id;

-- name: SetLibraryQuota :exec
UPDATE space_libraries SET quota_bytes = $2 WHERE id = $1;
