-- Notes (internal/notes): the index beside the Markdown files.

-- name: NotePage :one
SELECT p.id, p.file_id, p.title, p.etag, p.position, p.order_key, p.also_in, p.created_at, p.updated_at, p.updated_by, p.yseq, p.ylast,
       e.storage_key, e.path, e.parent_id
FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE p.id = $1;

-- name: NotePageByFile :one
SELECT id, etag, title FROM note_pages WHERE file_id = $1;

-- Serialises indexing one file: the listing's reindex and the observer
-- once raced here and left a page out (TestIndexRace). Then the id its
-- front matter claims: two files with one id written at once (a new page
-- asked for twice) are indexed one after the other, so one has it.
-- name: LockNoteFile :exec
SELECT pg_advisory_xact_lock(hashtext('hearth-notes-file:' || sqlc.arg(file_id)::bigint::text)),
       CASE WHEN sqlc.arg(page_id)::text <> '' THEN pg_advisory_xact_lock(hashtext('hearth-notes-page:' || sqlc.arg(page_id)::text)) END;

-- The pages of these files (a section's listing).
-- name: NotePagesByFiles :many
SELECT p.id, p.file_id, p.title, p.etag, p.position, p.order_key, p.created_at, p.updated_at,
       left(p.body, 200)::text AS snippet
FROM note_pages p WHERE p.file_id = ANY(sqlc.arg(file_ids)::bigint[]);

-- name: NotePagesByIDs :many
SELECT p.id, p.file_id, p.title, p.updated_at FROM note_pages p WHERE p.id = ANY(sqlc.arg(ids)::text[]);

-- name: UpsertNotePage :exec
INSERT INTO note_pages (id, file_id, title, body, etag, order_key, also_in, created_at, updated_at, updated_by)
VALUES ($1, $2, $3, $4, $5, sqlc.arg(order_key), sqlc.arg(also_in)::text[], sqlc.arg(created_at), now(), sqlc.narg(updated_by))
ON CONFLICT (id) DO UPDATE SET file_id = EXCLUDED.file_id, title = EXCLUDED.title, body = EXCLUDED.body,
    etag = EXCLUDED.etag, order_key = EXCLUDED.order_key, also_in = EXCLUDED.also_in, created_at = EXCLUDED.created_at,
    updated_at = CASE WHEN note_pages.etag = EXCLUDED.etag AND note_pages.title = EXCLUDED.title THEN note_pages.updated_at ELSE now() END,
    updated_by = COALESCE(EXCLUDED.updated_by, note_pages.updated_by);

-- name: DeleteNotePageByFile :exec
DELETE FROM note_pages WHERE file_id = $1 AND id <> sqlc.arg(keep)::text;

-- name: DeleteNotePage :exec
DELETE FROM note_pages WHERE id = $1;

-- name: SetNotePageEtag :exec
UPDATE note_pages SET etag = $2 WHERE id = $1;

-- A page's links, replacing those it had, in one statement (rows are
-- updated in place: a statement cannot delete and insert one key).
-- name: SetNoteLinks :exec
WITH gone AS (DELETE FROM note_links WHERE from_id = sqlc.arg(from_id)::text AND seq > cardinality(sqlc.arg(seqs)::int[]))
INSERT INTO note_links (from_id, seq, target, anchor, embed, to_id)
SELECT sqlc.arg(from_id)::text, unnest(sqlc.arg(seqs)::int[]), unnest(sqlc.arg(targets)::text[]), unnest(sqlc.arg(anchors)::text[]),
       unnest(sqlc.arg(embeds)::boolean[]), nullif(unnest(sqlc.arg(to_ids)::text[]), '')
ON CONFLICT (from_id, seq) DO UPDATE SET target = EXCLUDED.target, anchor = EXCLUDED.anchor, embed = EXCLUDED.embed, to_id = EXCLUDED.to_id;

-- A page's links as the index holds them (the ids kept across renames).
-- name: NoteLinksFrom :many
SELECT seq, target, anchor, embed, coalesce(to_id, '')::text AS to_id FROM note_links WHERE from_id = $1 ORDER BY seq;

-- The links by name that moving these pages may lead astray, with the
-- pages they name now: those in them, those to them, and those written
-- with a title one of them has (a name that was the only one of its kind
-- in a notebook may be so no longer).
-- name: NoteLinksAround :many
SELECT from_id, seq, target, anchor, to_id::text AS to_id FROM note_links
WHERE target <> '' AND to_id IS NOT NULL
  AND (from_id = ANY(sqlc.arg(ids)::text[]) OR to_id = ANY(sqlc.arg(ids)::text[]) OR target_key = ANY(sqlc.arg(titles)::text[]))
ORDER BY from_id, seq;

-- Links by name that a page of this title may resolve: unresolved ones,
-- and ones resolved to a page that is gone.
-- name: NoteLinksToResolve :many
SELECT l.from_id, l.seq, l.target FROM note_links l
WHERE l.target_key = sqlc.arg(key)::text AND l.target <> ''
  AND (l.to_id IS NULL OR NOT EXISTS (SELECT 1 FROM note_pages p WHERE p.id = l.to_id));

-- name: SetNoteLinkTarget :exec
UPDATE note_links SET to_id = nullif(sqlc.arg(to_id)::text, '') WHERE from_id = $1 AND seq = $2;

-- The pages linking to one.
-- name: NoteBacklinks :many
SELECT DISTINCT p.id, p.file_id, p.title FROM note_links l JOIN note_pages p ON p.id = l.from_id
WHERE l.to_id = $1 ORDER BY p.title;

-- A page's tags and anchors (headings, block ids), replacing what it
-- had, in one statement.
-- name: SetNoteTagsAnchors :exec
WITH gt AS (DELETE FROM note_tags WHERE page_id = sqlc.arg(page_id)::text AND NOT (tag = ANY(sqlc.arg(tags)::text[]))),
     ga AS (DELETE FROM note_anchors WHERE page_id = sqlc.arg(page_id)::text AND seq > cardinality(sqlc.arg(seqs)::int[])),
     t AS (INSERT INTO note_tags (page_id, tag) SELECT DISTINCT sqlc.arg(page_id)::text, unnest(sqlc.arg(tags)::text[]) ON CONFLICT DO NOTHING)
INSERT INTO note_anchors (page_id, seq, key, level)
SELECT sqlc.arg(page_id)::text, unnest(sqlc.arg(seqs)::int[]), unnest(sqlc.arg(keys)::text[]), unnest(sqlc.arg(levels)::int[])
ON CONFLICT (page_id, seq) DO UPDATE SET key = EXCLUDED.key, level = EXCLUDED.level;

-- Pages of a title (any case) in these storages: candidates for a
-- [[link]] by name.
-- name: NotePagesByTitle :many
SELECT p.id, p.file_id, e.storage_key, e.path FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE lower(p.title) = lower(sqlc.arg(title)::text) AND e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path LIKE 'Notebooks/%'
ORDER BY e.path LIMIT 50;

-- Every page row of these storages (reindex: which to keep).
-- name: NotePageFilesIn :many
SELECT p.id, p.file_id FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]);

-- Pages in these storages matching a search, best first, a page of the
-- order at a time (the header's Notes results and its Notes group). Only
-- files that are pages (/Notebooks/<notebook>/<section>/<page>.md)
-- count; the id ends the order, so two pages of one search never repeat
-- or skip a page.
-- name: SearchNotePages :many
SELECT p.id, p.file_id, p.title, left(p.body, 300)::text AS snippet, p.updated_at
FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path LIKE 'Notebooks/%/%/%.md'
  AND (p.search @@ to_tsquery('simple', sqlc.arg(query)::text) OR p.title ILIKE '%' || sqlc.arg(pattern)::text || '%')
ORDER BY ts_rank(p.search, to_tsquery('simple', sqlc.arg(query)::text)) DESC, p.updated_at DESC, p.id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- The same among the pages that have every one of these tags (lower
-- case), a tag standing for those under it too (area: area/topic). With no
-- words, the pages changed last come first.
-- name: SearchNotePagesTagged :many
SELECT p.id, p.file_id, p.title, left(p.body, 300)::text AS snippet, p.updated_at
FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path LIKE 'Notebooks/%/%/%.md'
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg(tags)::text[]) AS want(tag)
      WHERE NOT EXISTS (SELECT 1 FROM note_tags t WHERE t.page_id = p.id
          AND (lower(t.tag) = want.tag OR starts_with(lower(t.tag), want.tag || '/'))))
  AND (sqlc.arg(query)::text = '' OR p.search @@ to_tsquery('simple', sqlc.arg(query)::text) OR p.title ILIKE '%' || sqlc.arg(pattern)::text || '%')
ORDER BY CASE WHEN sqlc.arg(query)::text = '' THEN 0 ELSE ts_rank(p.search, to_tsquery('simple', sqlc.arg(query)::text)) END DESC, p.updated_at DESC, p.id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- Every tag of every page of these storages: the Tags list counts them
-- once the pages one cannot see are taken out, and a rename finds its
-- pages.
-- name: NoteTagsIn :many
SELECT t.tag, t.page_id, p.file_id
FROM note_tags t JOIN note_pages p ON p.id = t.page_id JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path LIKE 'Notebooks/%/%/%.md'
ORDER BY t.page_id, t.tag;

-- name: RecentNotePages :many
SELECT p.id, p.file_id, p.title, left(p.body, 200)::text AS snippet, p.updated_at
FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path LIKE 'Notebooks/%/%/%.md'
ORDER BY p.updated_at DESC, p.id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- ---------------------------------------------------------- co-editing --

-- name: NoteYState :one
SELECT ystate, yseq, ylast, etag FROM note_pages WHERE id = $1;

-- The first editor's state, only while there is none (two tabs opening a
-- page at once: one wins, the other loads it).
-- name: InitNoteYState :execrows
UPDATE note_pages SET ystate = $2, yseq = ylast WHERE id = $1 AND ystate IS NULL AND etag = $3;

-- Fold the updates up to seq into a saved state.
-- name: FoldNoteYState :execrows
UPDATE note_pages SET ystate = $2, yseq = sqlc.arg(seq)::bigint
WHERE id = $1 AND ystate IS NOT NULL AND yseq <= sqlc.arg(seq)::bigint AND sqlc.arg(seq)::bigint <= ylast;

-- name: DropNoteUpdates :exec
DELETE FROM note_updates WHERE page_id = $1 AND seq <= sqlc.arg(seq)::bigint;

-- The file changed outside: the co-editing state starts again from it,
-- with a number of its own: a tab that was asleep and still holds the
-- state before is behind the new one, not level with it.
-- name: ResetNoteYState :exec
UPDATE note_pages SET ystate = NULL, yseq = ylast + 1, ylast = ylast + 1 WHERE id = $1;

-- name: ClearNoteUpdates :exec
DELETE FROM note_updates WHERE page_id = $1;

-- name: NextNoteSeq :one
UPDATE note_pages SET ylast = ylast + 1 WHERE id = $1 AND ystate IS NOT NULL RETURNING ylast;

-- name: AddNoteUpdate :exec
INSERT INTO note_updates (page_id, seq, data) VALUES ($1, $2, $3);

-- name: NoteUpdatesAfter :many
SELECT seq, data FROM note_updates WHERE page_id = $1 AND seq > sqlc.arg(after)::bigint ORDER BY seq LIMIT 2000;

-- ------------------------------------------------------------ placements --

-- The placements Notes kept before syntax v2 (read until a page's
-- also-in says, and by `hearth notes migrate`).
-- name: NotePlacementsInSection :many
SELECT pl.page_id, p.file_id FROM note_placements pl JOIN note_pages p ON p.id = pl.page_id WHERE pl.section_id = $1;

-- name: NotePlacementsOfPage :many
SELECT section_id FROM note_placements WHERE page_id = $1 ORDER BY section_id;

-- name: DeleteNotePlacementsOfPage :exec
DELETE FROM note_placements WHERE page_id = $1;

-- Pages filed in a section by their also-in ("Notebook/Section").
-- name: NotePagesAlsoIn :many
SELECT p.id, p.file_id FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = sqlc.arg(storage_key)::text AND p.also_in @> ARRAY[sqlc.arg(place)::text];

-- --------------------------------------------------------------- folders --

-- name: NoteFolders :many
SELECT file_id, color, position FROM note_folders WHERE file_id = ANY(sqlc.arg(ids)::bigint[]);

-- Notebooks' settings files as last read.
-- name: NoteNotebooks :many
SELECT folder_id, file_id, settings, etag FROM note_notebooks WHERE folder_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: UpsertNoteNotebook :exec
INSERT INTO note_notebooks (folder_id, file_id, settings, etag) VALUES ($1, $2, $3, $4)
ON CONFLICT (folder_id) DO UPDATE SET file_id = EXCLUDED.file_id, settings = EXCLUDED.settings, etag = EXCLUDED.etag;

-- ------------------------------------------------------------ migration --

-- name: AddNoteMigration :exec
INSERT INTO note_migrations (run, owner_id, file_id, kind, path_before, path_after, etag_before, etag_after, version_id, detail)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: NoteMigrations :many
SELECT id, run, file_id, kind, path_before, path_after, etag_before, etag_after, version_id, detail, undone_at, at
FROM note_migrations WHERE owner_id = $1 AND (sqlc.arg(run)::text = '' OR run = sqlc.arg(run)::text) ORDER BY id;

-- name: UndoNoteMigration :exec
UPDATE note_migrations SET undone_at = now() WHERE id = $1;

-- Pages with co-editing edits no file holds yet (the migration lists them).
-- name: NotePagesWithUpdates :many
SELECT DISTINCT p.id, p.file_id FROM note_pages p JOIN note_updates u ON u.page_id = p.id
JOIN fs_entries e ON e.id = p.file_id WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]);

-- The fs entry of a page or folder (where it lives, its parent).
-- name: NoteEntry :one
SELECT id, storage_key, path, parent_id, is_dir, name, etag FROM fs_entries WHERE id = $1;

-- The page whose file is at path in a storage (resolving [[a/path]]).
-- name: NotePageByPath :one
SELECT p.id FROM note_pages p JOIN fs_entries e ON e.id = p.file_id WHERE e.storage_key = $1 AND e.path = $2;

-- Pages whose also-in names a section under this one (a renamed
-- section's or notebook's placements, to rewrite).
-- name: NotePagesAlsoInUnder :many
SELECT p.id, p.file_id FROM note_pages p JOIN fs_entries e ON e.id = p.file_id
WHERE e.storage_key = sqlc.arg(storage_key)::text
  AND EXISTS (SELECT 1 FROM unnest(p.also_in) a WHERE a = sqlc.arg(place)::text OR a LIKE sqlc.arg(place)::text || '/%');

-- The fs entry at a path in a storage (a section named in also-in).
-- name: NoteEntryByPath :one
SELECT id, storage_key, path, parent_id, is_dir, name, etag FROM fs_entries WHERE storage_key = $1 AND path = $2;

-- The index rows of files that are no longer pages (moved out of
-- /Notebooks in this storage, or into the trash, which keeps the entry
-- under a storage of its own): dropped after such a change.
-- Links to them no longer resolve (a page restored resolves them again).
-- name: DropNotePagesGone :exec
WITH gone AS (
    DELETE FROM note_pages p USING fs_entries e
    WHERE e.id = p.file_id AND (e.storage_key LIKE 'trash:%' OR e.storage_key = sqlc.arg(storage_key)::text
      AND (e.path NOT LIKE 'Notebooks/%/%/%.md' OR e.path LIKE 'Notebooks/%/\_resources/%'))
    RETURNING p.id)
UPDATE note_links SET to_id = NULL WHERE to_id IN (SELECT id FROM gone) AND target <> '';
