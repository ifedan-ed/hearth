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
    members_share = $8, comments = $9, moderation = $10 WHERE id = $1;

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
SELECT (SELECT count(*) FROM space_pages p WHERE p.space_id = $1 AND p.deleted_at IS NULL)::bigint AS pages,
       (SELECT count(*) FROM space_libraries l WHERE l.space_id = $1)::bigint AS libraries,
       (SELECT count(*) FROM tbl_tables x WHERE x.space_id = $1)::bigint AS lists;

-- ------------------------------------------------------------------ pages --

-- A new page goes last among its siblings (the wiki's order).
-- name: CreatePage :one
INSERT INTO space_pages (space_id, kind, parent_id, slug, title, content, draft_text, created_by, modified_by, icon, is_template, sort_order)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8, sqlc.arg(icon), sqlc.arg(is_template),
        (SELECT COALESCE(max(o.sort_order), 0) + 1 FROM space_pages o
         WHERE o.space_id = $1 AND o.kind = $2 AND o.parent_id IS NOT DISTINCT FROM $3))
RETURNING *;

-- Pages in the trash (deleted_at set) are left out of every read but the
-- trash's own.
-- name: GetPage :one
SELECT * FROM space_pages WHERE id = $1 AND space_id = $2 AND deleted_at IS NULL;

-- name: GetPageBySlug :one
SELECT * FROM space_pages WHERE space_id = $1 AND slug = $2 AND deleted_at IS NULL;

-- name: PageSlugTaken :one
SELECT EXISTS (SELECT 1 FROM space_pages WHERE space_id = $1 AND slug = $2);

-- name: ListPages :many
SELECT id, space_id, kind, parent_id, slug, title, state, major, minor, pub_title, published_at, scope_id,
       created_by, created_at, modified_by, modified_at, sort_order, icon, is_template,
       (pub_content IS NOT NULL)::boolean AS has_published
FROM space_pages WHERE space_id = $1 AND deleted_at IS NULL AND (sqlc.arg(kind)::text = '' OR kind = sqlc.arg(kind)::text)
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
       s.title AS space_title, s.slug AS space_slug,
       CASE WHEN s.comments = 'off' THEN 0 ELSE
           (SELECT count(*) FROM comments c WHERE c.kind = 'page' AND c.target_id = p.id AND NOT c.held) END::int AS comments
FROM space_pages p JOIN spaces s ON s.id = p.space_id LEFT JOIN users u ON u.id = p.published_by
WHERE p.kind = 'news' AND p.pub_content IS NOT NULL AND p.deleted_at IS NULL
  AND (sqlc.arg(only_spaces)::bigint[] = '{}' OR p.space_id = ANY(sqlc.arg(only_spaces)::bigint[]))
  AND COALESCE(p.scope_id, s.scope_id) = ANY(sqlc.arg(scopes)::bigint[])
ORDER BY p.published_at DESC LIMIT sqlc.arg(lim);

-- Wiki pages whose text names a title as a [[link]]; a template is its
-- editors' alone (is_template, for the caller).
-- name: WikiBacklinks :many
SELECT id, slug, title, icon, scope_id, is_template FROM space_pages
WHERE space_id = $1 AND kind = 'wiki' AND id <> $2 AND deleted_at IS NULL AND position(lower('[[' || sqlc.arg(title)::text || ']]') in lower(draft_text)) > 0
ORDER BY lower(title);

-- The newest matches among the pages whose scope is one of scopes; a
-- template only for editors.
-- name: SearchPages :many
SELECT id, kind, slug, title, pub_title, scope_id, (pub_content IS NOT NULL)::boolean AS has_published,
       left(CASE WHEN sqlc.arg(editor)::boolean THEN draft_text ELSE pub_text END, 200)::text AS snippet
FROM space_pages
WHERE space_id = sqlc.arg(space_id)::bigint AND deleted_at IS NULL
  AND COALESCE(scope_id, sqlc.arg(space_scope)::bigint) = ANY(sqlc.arg(scopes)::bigint[])
  AND (sqlc.arg(editor)::boolean OR (pub_content IS NOT NULL AND NOT is_template)) AND (
    CASE WHEN sqlc.arg(editor)::boolean THEN lower(title) || ' ' || lower(draft_text)
         ELSE lower(COALESCE(pub_title, '')) || ' ' || lower(pub_text) END) LIKE '%' || sqlc.arg(q)::text || '%'
ORDER BY modified_at DESC LIMIT 30;

-- ------------------------------------------------- the wiki's tree, trash --

-- name: SetPageLook :exec
UPDATE space_pages SET icon = $3, is_template = $4 WHERE id = $1 AND space_id = $2 AND deleted_at IS NULL;

-- name: SetPageParent :exec
UPDATE space_pages SET parent_id = $3 WHERE id = $1 AND space_id = $2 AND deleted_at IS NULL;

-- A wiki parent's children in their order (parent NULL: the top);
-- templates are listed apart and keep their own numbers.
-- name: WikiSiblings :many
SELECT id FROM space_pages
WHERE space_id = $1 AND kind = 'wiki' AND parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id) AND deleted_at IS NULL AND NOT is_template
ORDER BY sort_order, lower(title), id;

-- Numbers pages 1, 2, 3... in the order given (one statement per move).
-- name: SetSortOrder :exec
UPDATE space_pages p SET sort_order = o.n::int
FROM unnest(sqlc.arg(ids)::bigint[]) WITH ORDINALITY AS o(id, n)
WHERE p.id = o.id AND p.space_id = sqlc.arg(space_id);

-- Moves a page and every page under it to the trash, at one instant
-- (the instant names the deletion: restoring brings back what went with it).
-- name: TrashPageTree :many
WITH RECURSIVE t AS (
    SELECT p.id FROM space_pages p WHERE p.id = sqlc.arg(id) AND p.space_id = sqlc.arg(space_id) AND p.deleted_at IS NULL
    UNION
    SELECT c.id FROM space_pages c JOIN t ON c.parent_id = t.id WHERE c.deleted_at IS NULL)
UPDATE space_pages p SET deleted_at = now(), deleted_by = sqlc.arg(by) FROM t WHERE p.id = t.id RETURNING p.id, p.scope_id;

-- The trash: each deletion once, by the page that was deleted (pages
-- that went with it are counted, not listed).
-- name: TrashedPages :many
SELECT p.id, p.kind, p.title, p.icon, p.scope_id, p.deleted_at::timestamptz AS deleted_at,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS deleted_by_name,
       (SELECT count(*) FROM space_pages c WHERE c.space_id = p.space_id AND c.deleted_at = p.deleted_at)::bigint AS pages
FROM space_pages p
LEFT JOIN space_pages par ON par.id = p.parent_id
LEFT JOIN users u ON u.id = p.deleted_by
WHERE p.space_id = $1 AND p.deleted_at IS NOT NULL AND (par.id IS NULL OR par.deleted_at IS DISTINCT FROM p.deleted_at)
ORDER BY p.deleted_at DESC, p.id;

-- name: GetTrashedPage :one
SELECT * FROM space_pages WHERE id = $1 AND space_id = $2 AND deleted_at IS NOT NULL;

-- Brings back a page and the pages deleted with it; a page whose parent
-- is still in the trash comes back at the top.
-- name: RestorePageTree :many
WITH RECURSIVE r AS (
    SELECT p.id, p.deleted_at FROM space_pages p WHERE p.id = sqlc.arg(id) AND p.space_id = sqlc.arg(space_id) AND p.deleted_at IS NOT NULL
    UNION
    SELECT c.id, c.deleted_at FROM space_pages c JOIN r ON c.parent_id = r.id WHERE c.deleted_at = r.deleted_at)
UPDATE space_pages p SET deleted_at = NULL, deleted_by = NULL FROM r WHERE p.id = r.id RETURNING p.id;

-- name: DetachFromTrashedParent :exec
UPDATE space_pages p SET parent_id = NULL
WHERE p.id = $1 AND EXISTS (SELECT 1 FROM space_pages par WHERE par.id = p.parent_id AND par.deleted_at IS NOT NULL);

-- Deletes a trashed page and everything under it for good.
-- name: PurgePageTree :many
WITH RECURSIVE t AS (
    SELECT p.id FROM space_pages p WHERE p.id = sqlc.arg(id) AND p.space_id = sqlc.arg(space_id) AND p.deleted_at IS NOT NULL
    UNION
    SELECT c.id FROM space_pages c JOIN t ON c.parent_id = t.id)
DELETE FROM space_pages p USING t WHERE p.id = t.id RETURNING p.id, p.scope_id;

-- Deletions older than the trash keeps (by their first page).
-- name: ExpiredPageTrash :many
SELECT p.id, p.space_id FROM space_pages p
WHERE p.deleted_at < sqlc.arg(before)
  AND NOT EXISTS (SELECT 1 FROM space_pages par WHERE par.id = p.parent_id AND par.deleted_at IS NOT NULL)
ORDER BY p.deleted_at LIMIT 200;

-- -------------------------------------------------- published to the web --

-- Every page of a space readers could see (published, not in the trash),
-- with what a public link decides on: internal/spaces publish.go chooses
-- which of them one link shows.
-- name: PublishedTree :many
SELECT id, kind, parent_id, slug, COALESCE(pub_title, title)::text AS title, icon, scope_id, sort_order, is_template,
       published_at
FROM space_pages
WHERE space_id = $1 AND deleted_at IS NULL AND pub_content IS NOT NULL
ORDER BY sort_order, lower(COALESCE(pub_title, title)), id;

-- The team's chat: the newest Talk group open to the team (its members
-- join it from the space).
-- name: TeamChatRoom :one
SELECT id FROM talk_rooms WHERE open_team = $1 ORDER BY last_at DESC NULLS LAST, id DESC LIMIT 1;

-- name: PageSpace :one
SELECT space_id FROM space_pages WHERE id = $1 AND deleted_at IS NULL;

-- A published page's content and who published it, for a public link.
-- name: PublishedPage :one
SELECT p.id, p.kind, p.slug, COALESCE(p.pub_title, p.title)::text AS title, p.icon, p.pub_content, p.published_at,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS published_by
FROM space_pages p LEFT JOIN users u ON u.id = p.published_by
WHERE p.id = $1 AND p.space_id = $2 AND p.deleted_at IS NULL AND p.pub_content IS NOT NULL;

-- The published content of some of a space's pages (a public link's
-- news cards: their teasers and pictures in one round trip).
-- name: PublishedContents :many
SELECT id, pub_content FROM space_pages
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND space_id = sqlc.arg(space_id) AND deleted_at IS NULL AND pub_content IS NOT NULL;

-- Words in the published title or text of the pages a link shows.
-- name: SearchPublished :many
SELECT id, left(pub_text, 240)::text AS snippet FROM space_pages
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND deleted_at IS NULL AND pub_content IS NOT NULL
  AND (lower(COALESCE(pub_title, '')) || ' ' || lower(pub_text)) LIKE '%' || sqlc.arg(q)::text || '%' ESCAPE '\'
ORDER BY published_at DESC LIMIT 30;

-- Pages among the given ones whose published text links to a title.
-- name: PublishedBacklinks :many
SELECT id FROM space_pages
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND id <> sqlc.arg(id) AND deleted_at IS NULL
  AND position(lower('[[' || sqlc.arg(title)::text || ']]') in lower(pub_text)) > 0;

-- A space's public links (its own, its wiki's and its pages'), newest
-- first, with their makers' names and the pages' titles and scopes.
-- name: SpacePublicLinks :many
SELECT l.id, l.token, l.kind, l.target_id, (l.password_hash IS NOT NULL)::boolean AS has_password, l.expires_at, l.created_at,
       l.created_by, l.shows, COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS maker, COALESCE(p.title, '')::text AS page_title, p.scope_id AS page_scope
FROM public_links l
LEFT JOIN space_pages p ON l.kind = 'page' AND p.id = l.target_id
LEFT JOIN users u ON u.id = l.created_by
WHERE (l.kind IN ('space', 'wiki') AND l.target_id = sqlc.arg(space_id)) OR (l.kind = 'page' AND p.space_id = sqlc.arg(space_id))
ORDER BY l.created_at DESC;

-- What a space's public link shows beyond its pages (files, lists).
-- name: SetPublicLinkShows :exec
UPDATE public_links SET shows = sqlc.arg(shows)::text[] WHERE id = sqlc.arg(id);

-- name: DeleteSpacePublicLinks :exec
DELETE FROM public_links l
WHERE (l.kind IN ('space', 'wiki') AND l.target_id = sqlc.arg(space_id))
   OR (l.kind = 'page' AND l.target_id IN (SELECT p.id FROM space_pages p WHERE p.space_id = sqlc.arg(space_id)));

-- name: DeletePagePublicLinks :exec
DELETE FROM public_links WHERE kind = 'page' AND target_id = ANY(sqlc.arg(ids)::bigint[]);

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

-- The levels these accounts have in these libraries, one row for each
-- that has one (guests never have "everyone's").
-- name: LibraryLevels :many
SELECT l.storage_key, u.id AS user_id, s.members_share, max(g.level)::smallint AS level
FROM space_libraries l JOIN spaces s ON s.id = l.space_id
JOIN acl_grants g ON g.scope_id = COALESCE(l.scope_id, s.scope_id)
JOIN users u ON u.id = ANY(sqlc.arg(users)::bigint[])
WHERE l.storage_key = ANY(sqlc.arg(keys)::text[]) AND (
       (g.kind = 'user' AND g.principal_id = u.id)
    OR (g.kind = 'everyone' AND u.kind <> 'guest')
    OR (g.kind = 'group' AND EXISTS (SELECT 1 FROM group_members m WHERE m.group_id = g.principal_id AND m.user_id = u.id))
    OR (g.kind IN ('team', 'team_admins') AND EXISTS (SELECT 1 FROM team_members m WHERE m.team_id = g.principal_id AND m.user_id = u.id
            AND (g.kind = 'team' OR m.role IN ('owner', 'admin')))))
GROUP BY l.storage_key, u.id, s.members_share;

-- name: LibrariesOfSpaces :many
SELECT * FROM space_libraries WHERE space_id = ANY(sqlc.arg(spaces)::bigint[]) ORDER BY space_id, id;

-- name: ListLibraries :many
SELECT * FROM space_libraries WHERE space_id = $1 ORDER BY id;

-- Serialize changes of approval mode. Two concurrent "turn on" saves
-- must not run a second baseline over fresh drafts.
-- name: LockLibraryApproval :one
SELECT content_approval FROM space_libraries WHERE id = $1 AND space_id = $2 FOR NO KEY UPDATE;

-- File writes keep this mode until their metadata and requests commit.
-- name: LibraryForChange :one
SELECT l.*, s.title AS space_title FROM space_libraries l
JOIN spaces s ON s.id = l.space_id WHERE l.storage_key = $1 FOR SHARE OF l;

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
       (SELECT min(x.id) FROM space_libraries x WHERE x.space_id = s.id)::bigint AS first_id, s.slug AS space_slug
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

-- On the transition to approval, freeze files already visible to readers
-- in the same transaction. An unreviewed upload may later replace them.
-- name: PinLibraryFiles :exec
WITH existing AS (
    INSERT INTO space_doc_meta (file_id, library_id, approved_at)
    SELECT e.id, sqlc.arg(library_id), now() FROM fs_entries e
    WHERE e.storage_key = sqlc.arg(storage_key) AND NOT e.is_dir
    ORDER BY e.id
    ON CONFLICT (file_id) DO UPDATE SET library_id = EXCLUDED.library_id, approved_at = now(),
        approval = NULL, approval_comment = ''
    RETURNING file_id
)
INSERT INTO space_approved_files (file_id, etag, content_hash)
SELECT e.id, e.etag, e.content_hash
FROM existing x JOIN fs_entries e ON e.id = x.file_id
WHERE e.storage_key = sqlc.arg(storage_key) AND NOT e.is_dir
ON CONFLICT (file_id) DO UPDATE SET etag = EXCLUDED.etag, content_hash = EXCLUDED.content_hash;

-- Turning off ends requests for the previous approval cycle. Explicit
-- sign-off requests remain independent of this library setting.
-- name: CancelLibraryContentApprovals :exec
UPDATE space_approvals SET status = 'cancelled', decided_at = now()
WHERE target = 'file' AND purpose = 'content' AND status = 'pending' AND container_id = $1;

-- One query for a whole folder, a search or a single read. Only consult
-- history for files whose live content differs from the approved one.
-- name: ApprovedSpaceFiles :many
SELECT e.id, e.etag, m.library_id, coalesce(v.version_id, 0)::bigint AS version_id,
       coalesce(v.size, e.size)::bigint AS size, coalesce(v.mtime, e.mtime)::timestamptz AS mtime
FROM space_approved_files a JOIN fs_entries e ON e.id = a.file_id
JOIN space_doc_meta m ON m.file_id = e.id
JOIN space_libraries l ON l.id = m.library_id AND l.storage_key = e.storage_key
LEFT JOIN LATERAL (
    SELECT h.version_id, h.size, h.mtime FROM file_versions h
    WHERE a.etag <> e.etag AND a.content_hash IS DISTINCT FROM e.content_hash
      AND h.file_id = a.file_id AND h.content_hash = a.content_hash
    ORDER BY h.version_id DESC LIMIT 1
) v ON true
WHERE a.file_id = ANY(sqlc.arg(ids)::bigint[])
  AND (m.approval = 'approved' OR m.approved_at IS NOT NULL)
  AND (a.etag = e.etag OR a.content_hash = e.content_hash OR v.version_id IS NOT NULL);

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

-- name: CheckOutDoc :execrows
UPDATE space_doc_meta SET checked_out_by = $2, checked_out_at = now(), checkout_etag = $3
WHERE file_id = $1 AND (checked_out_by IS NULL OR checked_out_by = $2);

-- name: HandCheckOut :exec
UPDATE space_doc_meta SET checked_out_by = $2 WHERE file_id = $1 AND checked_out_by IS NOT NULL;

-- name: CheckInDoc :exec
UPDATE space_doc_meta SET checked_out_by = NULL, checked_out_at = NULL, checkout_etag = NULL, checkin_comment = $2 WHERE file_id = $1;

-- name: SetDocApproval :exec
UPDATE space_doc_meta SET approval = sqlc.narg(approval), approval_comment = sqlc.arg(approval_comment),
       approved_at = CASE WHEN sqlc.narg(approval)::text = 'approved' THEN now() ELSE approved_at END
WHERE file_id = sqlc.arg(file_id);

-- Whether a library's readers may hear of a file under content approval:
-- its newest content is approved, or was there when approval was turned on.
-- name: DocShownToReaders :one
SELECT EXISTS (SELECT 1 FROM space_doc_meta
    WHERE file_id = sqlc.arg(file_id)::bigint AND library_id = sqlc.arg(library_id)::bigint
      AND (approval = 'approved' OR (approval IS NULL AND approved_at IS NOT NULL)));

-- The files at or below a path that came to this library from elsewhere:
-- never recorded here, recorded for another library, or (when they were
-- moved) back with other content than was approved. Nothing when what was moved (root) is no
-- longer there: whoever changed it since tells of it. Locked, as
-- LockApprovalFile locks one.
-- name: LockArrivedFiles :many
SELECT e.id, e.name, e.etag FROM fs_entries e
LEFT JOIN space_doc_meta m ON m.file_id = e.id
LEFT JOIN space_approved_files a ON a.file_id = e.id
WHERE e.storage_key = sqlc.arg(storage_key)::text AND NOT e.is_dir
  AND (e.path = sqlc.arg(path)::text OR starts_with(e.path, sqlc.arg(path)::text || '/'))
  AND (m.file_id IS NULL OR m.library_id <> sqlc.arg(library_id)::bigint
       OR (sqlc.arg(moved)::boolean AND COALESCE(m.approval, 'approved') = 'approved' AND a.etag <> e.etag AND a.content_hash IS DISTINCT FROM e.content_hash))
  AND (e.id <> sqlc.arg(root_id)::bigint OR e.etag = sqlc.arg(root_etag)::text)
  AND EXISTS (SELECT 1 FROM fs_entries r WHERE r.id = sqlc.arg(root_id)::bigint
              AND r.storage_key = sqlc.arg(storage_key)::text AND r.path = sqlc.arg(path)::text)
ORDER BY e.id FOR UPDATE OF e;

-- Files new to a library start with no decision and nothing approved,
-- whatever another library decided about them.
-- name: ResetArrivedDocs :exec
WITH docs AS (
    INSERT INTO space_doc_meta (file_id, library_id)
    SELECT unnest(sqlc.arg(ids)::bigint[]), sqlc.arg(library_id)::bigint
    ON CONFLICT (file_id) DO UPDATE SET library_id = EXCLUDED.library_id, approval = NULL, approval_comment = '', approved_at = NULL
), requests AS (
    UPDATE space_approvals SET status = 'cancelled', decided_at = now()
    WHERE target = 'file' AND target_id = ANY(sqlc.arg(ids)::bigint[]) AND status = 'pending'
      AND (purpose = 'content' OR container_id IS DISTINCT FROM sqlc.arg(library_id)::bigint)
)
DELETE FROM space_approved_files WHERE file_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: SetDocHold :exec
UPDATE space_doc_meta SET hold = $2 WHERE file_id = $1;

-- Holds and check-outs on anything at or below a path, for a folder's
-- delete or move; '' is the whole library, for its own or its space's.
-- name: DocMetaUnder :many
SELECT m.file_id, m.hold, m.checked_out_by, m.added_at FROM space_doc_meta m JOIN fs_entries e ON e.id = m.file_id
WHERE e.storage_key = sqlc.arg(storage_key)::text
  AND (sqlc.arg(path)::text = '' OR e.path = sqlc.arg(path)::text OR starts_with(e.path, sqlc.arg(path)::text || '/'));

-- name: SearchLibraryFiles :many
SELECT e.id, e.storage_key, e.path, e.name, e.is_dir, e.mtime, e.etag FROM fs_entries e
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

-- A sign-off names at most twenty people. Check active accounts together
-- against the item's effective scope, including implicit grants. A row
-- with a scope of its own never falls back to the list or space.
-- name: ItemSignOffLevels :many
WITH people AS (
    SELECT id, kind FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND disabled_at IS NULL
), principals AS (
    SELECT id, 'user'::text AS kind, id AS principal FROM people
    UNION ALL
    SELECT id, 'everyone', 0 FROM people WHERE kind <> 'guest'
    UNION ALL
    SELECT p.id, 'group', m.group_id FROM people p JOIN group_members m ON m.user_id = p.id
    UNION ALL
    SELECT p.id, 'team', m.team_id FROM people p JOIN team_members m ON m.user_id = p.id
    UNION ALL
    SELECT p.id, 'team_admins', m.team_id FROM people p JOIN team_members m ON m.user_id = p.id
    WHERE m.role IN ('owner', 'admin')
)
SELECT p.id AS user_id, max(g.level)::smallint AS level
FROM principals p JOIN acl_grants g ON g.kind = p.kind AND g.principal_id = p.principal
JOIN acl_scopes sc ON sc.id = g.scope_id
WHERE g.scope_id = sqlc.arg(scope_id)::bigint AND sc.space_id = sqlc.arg(space_id)::bigint
GROUP BY p.id;

-- name: CreateApproval :one
INSERT INTO space_approvals (space_id, target, purpose, target_id, container_id, title, message, requested_by, approvers, mode, due_at, file_etag, draft_version)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12,
    (SELECT r.version FROM tbl_rows r WHERE $2::text = 'item' AND r.id = $4 AND r.table_id = $5
       AND r.approval IS NOT NULL AND r.approval <> 'approved')) RETURNING *;

-- A sign-off can finish before the content review. Only publication of
-- the same version makes those earlier conversations part of public history.
-- name: PublishItemApprovals :exec
UPDATE space_approvals SET draft_version = NULL
WHERE target = 'item' AND target_id = $1 AND container_id = $2 AND draft_version = $3;

-- name: GetApproval :one
SELECT * FROM space_approvals WHERE id = $1;

-- name: PendingApprovalFor :one
SELECT * FROM space_approvals WHERE target = $1 AND target_id = $2 AND purpose = $3 AND status = 'pending'
ORDER BY id DESC LIMIT 1;

-- Always lock the document, item or page before the request. The
-- observers that replace pending requests write in this order too.
-- name: LockApprovalFile :one
SELECT e.etag FROM fs_entries e JOIN space_libraries l ON l.storage_key = e.storage_key
WHERE e.id = sqlc.arg(file_id) AND l.id = sqlc.arg(library_id) AND NOT e.is_dir
FOR UPDATE OF e;

-- name: LockApprovalPage :one
SELECT id FROM space_pages WHERE id = $1 AND space_id = $2 AND deleted_at IS NULL FOR UPDATE;

-- name: LockApprovalStatus :one
SELECT status FROM space_approvals WHERE id = $1 FOR UPDATE;

-- name: LockFileContentApproval :one
SELECT * FROM space_approvals
WHERE target = 'file' AND target_id = $1 AND container_id = $2 AND purpose = 'content' AND status = 'pending'
ORDER BY id DESC LIMIT 1 FOR UPDATE;

-- name: SetApprovalStatus :exec
UPDATE space_approvals SET status = $2, decided_at = CASE WHEN $2 = 'pending' THEN NULL ELSE now() END WHERE id = $1;

-- name: AddApprovalResponse :exec
INSERT INTO space_approval_responses (approval_id, user_id, decision, comment) VALUES ($1, $2, $3, $4)
ON CONFLICT (approval_id, user_id) DO UPDATE SET decision = EXCLUDED.decision, comment = EXCLUDED.comment, at = now();

-- name: ApprovalResponses :many
SELECT r.user_id, r.decision, r.comment, r.at, COALESCE(NULLIF(u.display_name, ''), u.username)::text AS name
FROM space_approval_responses r JOIN users u ON u.id = r.user_id WHERE r.approval_id = $1 ORDER BY r.at;

-- name: ApprovalResponsesFor :many
SELECT r.approval_id, r.decision, r.comment, r.at, COALESCE(NULLIF(u.display_name, ''), u.username)::text AS name
FROM space_approval_responses r JOIN users u ON u.id = r.user_id
WHERE r.approval_id = ANY(sqlc.arg(ids)::bigint[])
ORDER BY r.approval_id, r.at, r.user_id;

-- Approvals a person is asked for or asked for themselves, newest first.
-- Resolve only the IDs this user may see. The OFFSET 0 on each
-- correlated lookup keeps Postgres from flattening the view and joining
-- every file and item to the whole approval history on each badge read.
-- name: MyApprovals :many
WITH wanted AS (
    SELECT id FROM space_approvals
    WHERE status='pending' AND approvers @> ARRAY[sqlc.arg(user_id)::bigint]
    UNION
    SELECT id FROM space_approvals
    WHERE status <> 'pending' AND created_at > now() - interval '30 days'
      AND approvers @> ARRAY[sqlc.arg(user_id)::bigint]
    UNION
    SELECT id FROM space_approvals
    WHERE requested_by IS NOT NULL AND requested_by = sqlc.arg(user_id)::bigint AND status = 'pending'
    UNION
    SELECT id FROM space_approvals
    WHERE requested_by IS NOT NULL AND requested_by = sqlc.arg(user_id)::bigint AND status <> 'pending'
      AND created_at > now() - interval '30 days'
)
SELECT a.*, s.title AS space_title, s.slug AS space_slug,
       coalesce(v.file_current AND (a.purpose = 'signoff' OR v.scope_id = ANY(sqlc.arg(full_scopes)::bigint[])),false)::boolean AS can_decide,
       v.file_path::text AS file_path, v.file_name::text AS file_name,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS requester,
       EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = sqlc.arg(user_id)::bigint)::boolean AS answered
FROM wanted w JOIN space_approvals a ON a.id = w.id JOIN spaces s ON s.id = a.space_id LEFT JOIN users u ON u.id = a.requested_by
JOIN LATERAL (
    SELECT t.scope_id, t.row_author, t.own_only, t.file_current, t.published, t.file_path, t.file_name
    FROM space_approval_targets t WHERE t.approval_id = a.id OFFSET 0
) v ON true
WHERE (a.status <> 'pending' OR a.purpose <> 'signoff' OR v.file_current) AND CASE
    WHEN v.scope_id = ANY(sqlc.arg(full_scopes)::bigint[]) THEN true
    WHEN a.purpose <> 'signoff' AND a.requested_by IS DISTINCT FROM sqlc.arg(user_id)::bigint THEN false
    WHEN v.own_only AND v.row_author IS DISTINCT FROM sqlc.arg(user_id)::bigint THEN false
    WHEN v.scope_id = ANY(sqlc.arg(edit_scopes)::bigint[]) THEN true
    ELSE v.scope_id = ANY(sqlc.arg(read_scopes)::bigint[]) AND (v.published OR v.row_author = sqlc.arg(user_id)::bigint)
END
ORDER BY (a.status = 'pending') DESC, a.id DESC LIMIT 200;

-- name: CountMyPendingApprovals :one
SELECT count(*) FROM space_approvals a
JOIN LATERAL (
    SELECT t.scope_id, t.row_author, t.own_only, t.file_current, t.published
    FROM space_approval_targets t WHERE t.approval_id = a.id OFFSET 0
) v ON true
WHERE a.status = 'pending' AND v.file_current AND a.approvers @> ARRAY[sqlc.arg(user_id)::bigint]
  AND CASE
    WHEN v.scope_id = ANY(sqlc.arg(full_scopes)::bigint[]) THEN true
    WHEN a.purpose <> 'signoff' THEN false
    WHEN v.own_only AND v.row_author IS DISTINCT FROM sqlc.arg(user_id)::bigint THEN false
    WHEN v.scope_id = ANY(sqlc.arg(edit_scopes)::bigint[]) THEN true
    ELSE v.scope_id = ANY(sqlc.arg(read_scopes)::bigint[]) AND (v.published OR v.row_author = sqlc.arg(user_id)::bigint)
END
  AND NOT EXISTS (SELECT 1 FROM space_approval_responses r WHERE r.approval_id = a.id AND r.user_id = sqlc.arg(user_id)::bigint);

-- A new version supersedes old requests. A sign-off already requested
-- for this very revision may precede the file-change notification.
-- name: CancelObsoleteFileApprovals :exec
UPDATE space_approvals SET status = 'cancelled', decided_at = now()
WHERE target = 'file' AND target_id = sqlc.arg(file_id)::bigint AND status = 'pending'
    AND (purpose = 'content' OR (purpose = 'signoff' AND file_etag IS DISTINCT FROM sqlc.arg(etag)::text));

-- A rename, a move or a restore gives a file a new etag for the same
-- content: what names that revision by its etag goes along, the requests
-- waiting for a decision on it and the content a check-out began with.
-- name: CarryFileRevision :exec
WITH asked AS (
    UPDATE space_approvals SET file_etag = sqlc.arg(etag)::text
    WHERE target = 'file' AND target_id = sqlc.arg(file_id)::bigint AND status = 'pending' AND file_etag = sqlc.arg(was)::text
)
UPDATE space_doc_meta SET checkout_etag = sqlc.arg(etag)::text
WHERE file_id = sqlc.arg(file_id)::bigint AND checkout_etag = sqlc.arg(was)::text;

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
SELECT id FROM space_alerts WHERE frequency = 'daily' AND cardinality(pending) > 0 ORDER BY id;

-- name: ClearAlert :exec
UPDATE space_alerts SET pending = '{}' WHERE id = $1;

-- ---------------------------------------------------------------- helpers --

-- name: ActiveUserIDs :many
SELECT id FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND disabled_at IS NULL;

-- name: UserNames :many
SELECT id, COALESCE(NULLIF(display_name, ''), username)::text AS name FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND kind <> 'remote';

-- name: DropDocValue :exec
UPDATE space_doc_meta SET data = data - sqlc.arg(key)::text WHERE library_id = $1;

-- An alert to send, locked: a change queueing a line meanwhile is either
-- in its lines or queued after they are cleared.
-- name: LockAlert :one
SELECT * FROM space_alerts WHERE id = $1 FOR UPDATE;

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
WHERE p.id = ANY(sqlc.arg(ids)::bigint[]) AND p.pub_content IS NOT NULL AND p.deleted_at IS NULL;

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

-- ------------------------------------------------- comments under pages --

-- A page's comment with what the review needs of its page and space.
-- name: PageCommentOf :one
SELECT c.id, c.target_id AS page_id, p.space_id, c.held
FROM comments c JOIN space_pages p ON p.id = c.target_id
WHERE c.id = $1 AND c.kind = 'page' AND p.deleted_at IS NULL;

-- Held comments waiting for review: in the scopes given (the pages one
-- manages), or everywhere (admins).
-- name: HeldPageComments :many
SELECT c.id, c.body, c.scores, c.created_at, c.parent_id,
       COALESCE(NULLIF(u.display_name, ''), u.username, '')::text AS author_name,
       p.id AS page_id, p.kind AS page_kind, COALESCE(p.pub_title, p.title)::text AS page_title,
       s.id AS space_id, s.slug AS space_slug, s.title AS space_title
FROM comments c
JOIN space_pages p ON c.kind = 'page' AND p.id = c.target_id AND p.deleted_at IS NULL
JOIN spaces s ON s.id = p.space_id
LEFT JOIN users u ON u.id = c.author_id
WHERE c.held AND (@everywhere::boolean OR COALESCE(p.scope_id, s.scope_id) = ANY(@scopes::bigint[]))
ORDER BY c.id LIMIT 200;

-- name: CountHeldPageComments :one
SELECT count(*) FROM comments c
JOIN space_pages p ON c.kind = 'page' AND p.id = c.target_id AND p.deleted_at IS NULL
JOIN spaces s ON s.id = p.space_id
WHERE c.held AND COALESCE(p.scope_id, s.scope_id) = ANY(@scopes::bigint[]);

-- --------------------------------------------------- asking to join (join.go) --

-- Asks, or asks again once a decline is old enough; no row changed means
-- the managers were told already.
-- name: AskToJoinSpace :execrows
INSERT INTO space_join_requests (space_id, user_id) VALUES ($1, $2)
ON CONFLICT (space_id, user_id) DO UPDATE SET asked_at = now(), declined_at = NULL
WHERE space_join_requests.declined_at < now() - interval '30 days';

-- name: SpaceJoinRequests :many
SELECT u.id, u.username, COALESCE(NULLIF(u.display_name, ''), u.username)::text AS name, r.asked_at
FROM space_join_requests r JOIN users u ON u.id = r.user_id
WHERE r.space_id = $1 AND r.declined_at IS NULL AND u.disabled_at IS NULL
ORDER BY r.asked_at, u.id LIMIT 200;

-- name: ApproveSpaceJoin :execrows
DELETE FROM space_join_requests WHERE space_id = $1 AND user_id = $2 AND declined_at IS NULL;

-- name: DeclineSpaceJoin :execrows
UPDATE space_join_requests SET declined_at = now() WHERE space_id = $1 AND user_id = $2 AND declined_at IS NULL;

-- ------------------------------------------------ templates' parts (uses.go) --

-- One set-up of a space at a time. NO KEY: rows that name the space can
-- still be written meanwhile.
-- name: LockSpaceSetUp :one
SELECT id FROM spaces WHERE id = $1 FOR NO KEY UPDATE;

-- name: SpaceUseParts :many
SELECT * FROM space_use_parts WHERE space_id = $1;

-- name: SetSpaceUsePart :exec
INSERT INTO space_use_parts (space_id, use, kind, part, target_id, major) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (space_id, use, kind, part) DO UPDATE SET target_id = EXCLUDED.target_id, major = EXCLUDED.major;
