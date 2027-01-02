-- name: GetEntry :one
SELECT * FROM fs_entries WHERE storage_key = $1 AND path = $2;

-- name: GetEntryByID :one
SELECT * FROM fs_entries WHERE id = $1;

-- name: ListChildren :many
SELECT * FROM fs_entries WHERE parent_id = $1 ORDER BY name;

-- Record one entry as found on its backend (a listing, a scan, a path
-- seen for the first time, a folder just made), and give it the storage's
-- next change number when a sync client must see what changed
-- (docs/sync-api.md 6.2): a new entry, another kind, name or folder, or
-- for a file another size or mtime. A folder's own time changing takes no
-- number. A file whose size, mtime or kind differs from its row gets the
-- new etag (the etag argument) and an unknown hash: its bytes may have
-- changed behind Hearth's back, and a known hash is never stale. One that
-- agrees keeps both. (A write of Hearth's own records its row with
-- PutFile.) The number is taken last, inside this one statement, so the
-- storage's head row is locked only until it commits (fs_feed_heads).
-- Entries in the trash (storage "trash:<id>") take no numbers.
--
-- Lock order (internal/files/feed.go): the folder the entry is in (par),
-- the entry's own row (old), then the head (num). par is FOR KEY SHARE,
-- the lock the foreign key on parent_id would otherwise take only at the
-- insert, after the head.
--
-- Nothing is recorded (no row is returned) when the folder is no longer
-- where the caller saw it (moved, trashed or deleted since): the row would
-- name a path its folder is not at. Callers hold the place (internal/files
-- hold.go), which holds the folders above it shared, so this does not
-- happen to them; it stays as the database's own guard. ok is read as a
-- scalar subquery in old's and the insert's WHERE: a constant condition,
-- so Postgres settles it (locks par) before it reads any row of
-- fs_entries.
-- name: UpsertEntry :one
WITH par AS (
    SELECT p.id FROM fs_entries p
    WHERE p.id = sqlc.narg(parent_id)::bigint AND p.storage_key = sqlc.arg(storage_key)::text AND p.path = sqlc.arg(parent_path)::text
    FOR KEY SHARE
), ok AS (
    SELECT (sqlc.narg(parent_id)::bigint IS NULL OR EXISTS (SELECT 1 FROM par)) AS yes
), old AS (
    SELECT o.is_dir, o.size, o.mtime, o.name, o.parent_id, o.content_hash FROM fs_entries o
    WHERE (SELECT yes FROM ok) AND o.storage_key = sqlc.arg(storage_key)::text AND o.path = sqlc.arg(path)::text
    FOR UPDATE
), need AS (
    SELECT (SELECT yes FROM ok) AND (NOT EXISTS (SELECT 1 FROM old) OR EXISTS (
        SELECT 1 FROM old
        WHERE old.is_dir <> sqlc.arg(is_dir)::boolean OR old.name <> sqlc.arg(name)::text
           OR old.parent_id IS DISTINCT FROM sqlc.narg(parent_id)::bigint
           OR (NOT sqlc.arg(is_dir)::boolean AND (old.size <> sqlc.arg(size)::bigint OR old.mtime <> sqlc.arg(mtime)::timestamptz))
    )) AS yes
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) SELECT sqlc.arg(storage_key)::text, 1 FROM need
    WHERE need.yes AND NOT starts_with(sqlc.arg(storage_key)::text, 'trash:')
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.seq
)
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime, change_seq)
SELECT sqlc.arg(storage_key)::text, sqlc.arg(path)::text, sqlc.narg(parent_id)::bigint, sqlc.arg(name)::text, sqlc.arg(is_dir)::boolean,
       sqlc.arg(size)::bigint, sqlc.arg(mtime)::timestamptz, sqlc.arg(etag)::text, sqlc.arg(mime)::text,
       coalesce((SELECT seq FROM num), 0)
WHERE (SELECT yes FROM ok)
ON CONFLICT (storage_key, path) DO UPDATE SET
    parent_id = EXCLUDED.parent_id,
    name = EXCLUDED.name,
    is_dir = EXCLUDED.is_dir,
    size = CASE WHEN EXCLUDED.is_dir THEN fs_entries.size ELSE EXCLUDED.size END,
    mtime = EXCLUDED.mtime,
    mime = EXCLUDED.mime,
    etag = CASE WHEN fs_entries.is_dir <> EXCLUDED.is_dir
                  OR (NOT EXCLUDED.is_dir AND (fs_entries.size <> EXCLUDED.size OR fs_entries.mtime <> EXCLUDED.mtime))
                THEN EXCLUDED.etag ELSE fs_entries.etag END,
    content_hash = CASE WHEN fs_entries.is_dir <> EXCLUDED.is_dir
                          OR (NOT EXCLUDED.is_dir AND (fs_entries.size <> EXCLUDED.size OR fs_entries.mtime <> EXCLUDED.mtime)) THEN NULL
                        ELSE fs_entries.content_hash END,
    exec = CASE WHEN EXCLUDED.is_dir THEN false ELSE fs_entries.exec END,
    change_seq = coalesce((SELECT seq FROM num), fs_entries.change_seq),
    updated_at = now()
RETURNING *;

-- A folder and everything under it. starts_with(path, folder || '/') is a
-- range of the unique index on (storage_key, path) because paths are in
-- the "C" collation (migration 53); every subtree query here is written
-- that way.
-- name: DeleteEntryTree :exec
DELETE FROM fs_entries WHERE storage_key = $1 AND (path = sqlc.arg(path)::text OR starts_with(path, sqlc.arg(path)::text || '/'));

-- Removes entries a listing found gone from their backend, each only if
-- it is still at the place where it was missed, and gives the ids removed.
-- A listing reads the rows, then the backend, then comes here: a move of
-- the entry that committed in between (this statement waits for it, the
-- move holds the row) put it elsewhere, and what is elsewhere was not
-- missed. Without the check the statement removed the moved folder's
-- rows by their ids, with the shares and versions hung on them.
-- name: VanishEntries :many
DELETE FROM fs_entries f
USING generate_subscripts(sqlc.arg(ids)::bigint[], 1) AS i
WHERE f.id = (sqlc.arg(ids)::bigint[])[i] AND f.storage_key = sqlc.arg(storage_key)::text AND f.path = (sqlc.arg(paths)::text[])[i]
RETURNING f.id;

-- An entry found where the backend now holds another kind of thing at a
-- path whose row was just removed (internal/files feed.go, kindChanged):
-- inserted without a number, which it is given after its marker's.
-- name: InsertFoundEntry :one
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime, change_seq)
VALUES (sqlc.arg(storage_key), sqlc.arg(path), sqlc.arg(parent_id), sqlc.arg(name), sqlc.arg(is_dir), sqlc.arg(size),
        sqlc.arg(mtime), sqlc.arg(etag), sqlc.arg(mime), 0)
RETURNING *;

-- name: SetChangeSeq :one
UPDATE fs_entries SET change_seq = sqlc.arg(seq) WHERE id = sqlc.arg(id) RETURNING *;

-- name: DeleteEntries :exec
DELETE FROM fs_entries WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- A change inside: every folder above gets a new etag, the size difference
-- and the time.
-- The rows are locked in path order first (a folder before what is in
-- it: the paths are one entry's ancestors), the order of every other
-- statement (internal/files/feed.go), so two changes in one folder tree
-- never lock its folders in opposite orders (a deadlock). By id, as it
-- was, a folder moved below a younger one was locked before it.
-- name: PropagateChange :exec
UPDATE fs_entries SET etag = sqlc.arg(etag)::text || '-' || fs_entries.id::text, size = greatest(fs_entries.size + sqlc.arg(delta)::bigint, 0),
       mtime = greatest(fs_entries.mtime, now()), updated_at = now()
FROM (SELECT l.id FROM fs_entries l WHERE l.storage_key = sqlc.arg(storage_key)::text AND l.path = ANY(sqlc.arg(paths)::text[]) ORDER BY l.path COLLATE "C" FOR UPDATE) AS locked
WHERE fs_entries.id = locked.id;

-- name: SetDirSize :exec
UPDATE fs_entries SET size = $2 WHERE id = $1;

-- Moving within one storage, or to another storage on the same primary
-- store: ids, and everything hung on them, stay.
-- The ids moved are returned: a move to another storage numbers each of
-- them in the new one (internal/files, feed.go).
-- The folder an entry is put in is locked before the entry's own rows,
-- by the transaction that moves or restores it: giving the entry its new
-- parent locks that folder for the foreign key, which must not come after
-- the entry's rows (feed.go's order: a folder before what is in it).
-- No row: the folder is no longer at that place (moved or gone since the
-- caller looked), and nothing may be put in it there.
-- Locks an entry's own row (a file being written), after the folders
-- above it and before anything is hung on it (its kept version, whose
-- foreign key would lock the row by itself, before the folders).
-- name: LockEntry :exec
SELECT id FROM fs_entries WHERE storage_key = sqlc.arg(storage_key)::text AND path = sqlc.arg(path)::text FOR UPDATE;

-- Locks the folders at these paths of one storage, in path order (a
-- folder before what is in it): a change that tells the folders above
-- two places locks them all first, so its two updates cannot take them
-- in another order than a change elsewhere does.
-- name: LockPaths :exec
SELECT id FROM fs_entries WHERE storage_key = sqlc.arg(storage_key)::text AND path = ANY(sqlc.arg(paths)::text[])
ORDER BY path COLLATE "C" FOR UPDATE;

-- name: LockFolder :one
SELECT id FROM fs_entries WHERE id = $1 AND storage_key = sqlc.arg(storage_key)::text AND path = sqlc.arg(path)::text FOR KEY SHARE;

-- The rows are locked in path order first (a folder before what is in
-- it), the order UpsertEntry locks a folder and then an entry in it, so
-- a move and a write below it never hold one row each and wait for the
-- other's.
-- name: MoveEntryTree :many
UPDATE fs_entries SET
    storage_key = sqlc.arg(to_key)::text,
    path = sqlc.arg(to_path)::text || substr(fs_entries.path, length(sqlc.arg(from_path)::text) + 1),
    updated_at = now()
FROM (SELECT l.id FROM fs_entries l
      WHERE l.storage_key = sqlc.arg(from_key)::text
        AND (l.path = sqlc.arg(from_path)::text OR starts_with(l.path, sqlc.arg(from_path)::text || '/'))
      ORDER BY l.path COLLATE "C" FOR UPDATE) AS locked
WHERE fs_entries.id = locked.id
RETURNING fs_entries.id;

-- name: SetEntryPlace :exec
UPDATE fs_entries SET parent_id = $2, name = $3, mtime = $4, etag = $5 WHERE id = $1;

-- name: SumChildren :one
SELECT coalesce(sum(size), 0)::bigint FROM fs_entries WHERE parent_id = $1;

-- Search by name a page at a time (the header's Files results and its
-- Files group): the mounts' storages and roots as two arrays, pairwise
-- (root '' is the whole storage), so a shared folder's storage is read
-- only inside that folder and a page is full without reading more rows
-- than it shows. The order (an exact name first, then the newest, then
-- the id) has a unique key; the next page starts after the last row of
-- the one before (keyset), never at an offset. pattern is the typed text
-- escaped for LIKE, name the typed text itself; exact is the order's
-- first key as Postgres computed it (the next page's cursor keeps it, so
-- Go never redoes lower() under the column's collation). What lies in an
-- end-to-end encrypted folder has only the name its browser made up for
-- the server, so it is left out here, and in the lists below.
-- name: SearchNamesPage :many
WITH sealed AS MATERIALIZED (
    SELECT r.storage_key AS k, r.path FROM crypt_folders c JOIN fs_entries r ON r.id = c.entry_id
    WHERE c.mode = 'e2ee' AND r.storage_key = ANY(sqlc.arg(keys)::text[])
)
SELECT sqlc.embed(e), lower(e.name) = lower(sqlc.arg(name)::text) AS exact FROM fs_entries e
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path <> ''
  AND lower(e.name) LIKE '%' || lower(sqlc.arg(pattern)::text) || '%'
  AND EXISTS (SELECT 1 FROM (SELECT unnest(sqlc.arg(keys)::text[]) AS k, unnest(sqlc.arg(roots)::text[]) AS r) m
              WHERE m.k = e.storage_key AND (m.r = '' OR e.path = m.r OR starts_with(e.path, m.r || '/')))
  AND NOT EXISTS (SELECT 1 FROM sealed x WHERE x.k = e.storage_key AND (x.path = '' OR starts_with(e.path, x.path || '/')))
  AND (NOT sqlc.arg(after)::bool
       OR (lower(e.name) = lower(sqlc.arg(name)::text), e.mtime, e.id) < (sqlc.arg(after_exact)::bool, sqlc.arg(after_mtime)::timestamptz, sqlc.arg(after_id)::bigint))
ORDER BY lower(e.name) = lower(sqlc.arg(name)::text) DESC, e.mtime DESC, e.id DESC
LIMIT sqlc.arg(lim);

-- Only after the first page found no literal matches. Keep the same
-- visible roots and keyset as SearchNamesPage. A page in progress stays
-- on this list if a new literal match appears while it is being read.
-- name: SearchSimilarNamesPage :many
WITH sealed AS MATERIALIZED (
    SELECT r.storage_key AS k, r.path FROM crypt_folders c JOIN fs_entries r ON r.id = c.entry_id
    WHERE c.mode = 'e2ee' AND r.storage_key = ANY(sqlc.arg(keys)::text[])
)
SELECT e.* FROM fs_entries e
WHERE e.storage_key = ANY(sqlc.arg(keys)::text[]) AND e.path <> ''
  AND lower(e.name) LIKE ANY(sqlc.arg(patterns)::text[])
  AND lower(e.name) NOT LIKE '%' || lower(sqlc.arg(name)::text) || '%'
  AND EXISTS (SELECT 1 FROM (SELECT unnest(sqlc.arg(keys)::text[]) AS k, unnest(sqlc.arg(roots)::text[]) AS r) m
              WHERE m.k = e.storage_key AND (m.r = '' OR e.path = m.r OR starts_with(e.path, m.r || '/')))
  AND NOT EXISTS (SELECT 1 FROM sealed x WHERE x.k = e.storage_key AND (x.path = '' OR starts_with(e.path, x.path || '/')))
  AND (NOT sqlc.arg(after)::bool OR (e.mtime, e.id) < (sqlc.arg(after_mtime)::timestamptz, sqlc.arg(after_id)::bigint))
ORDER BY e.mtime DESC, e.id DESC
LIMIT sqlc.arg(lim);

-- The newest files of these storages: the newest lim of each, through
-- fs_entries_recent, then the newest lim of those. As one scan of
-- storage_key = ANY(keys) ordered by mtime, the index could give no
-- order across two storages, and Postgres read every file of them all
-- (84 ms for 30,000 files; 3 ms per storage this way). Notes' area of
-- a home storage (the folder notes_root and everything under it: pages,
-- _notebook.json, _resources) is left out here, before the limit, so a
-- run of note edits never empties the list; Notes has its own recent
-- pages. And of a storage only what is under one of its roots (as
-- RecentFilesOfKind): the changes beside a shared folder fill no place.
-- name: RecentFiles :many
WITH sealed AS MATERIALIZED (
    SELECT r.storage_key AS k, r.path FROM crypt_folders c JOIN fs_entries r ON r.id = c.entry_id
    WHERE c.mode = 'e2ee' AND r.storage_key = ANY(sqlc.arg(keys)::text[])
), mounts AS (
    SELECT unnest(sqlc.arg(keys)::text[]) AS k, unnest(sqlc.arg(roots)::text[]) AS r
)
SELECT f.* FROM (SELECT DISTINCT mounts.k FROM mounts) AS s
CROSS JOIN LATERAL (SELECT * FROM fs_entries e WHERE e.storage_key = s.k AND NOT e.is_dir
                      AND EXISTS (SELECT 1 FROM mounts m WHERE m.k = s.k AND (m.r = '' OR e.path = m.r OR starts_with(e.path, m.r || '/')))
                      AND NOT (starts_with(s.k, 'home:') AND starts_with(e.path, sqlc.arg(notes_root)::text || '/'))
                      AND NOT EXISTS (SELECT 1 FROM sealed x WHERE x.k = e.storage_key AND (x.path = '' OR starts_with(e.path, x.path || '/')))
                    ORDER BY e.mtime DESC LIMIT sqlc.arg(lim)) f
ORDER BY f.mtime DESC
LIMIT sqlc.arg(lim);

-- RecentFiles of one kind (file_kind, the index fs_entries_recent_kind),
-- with the files used lately among them: those ids at those times, taken
-- into the order when they were used after they changed. A page at a time
-- (skip rows, then lim), only names holding pattern (the words escaped
-- for LIKE; '' is every name), and of a storage only what is under one of
-- its roots (as SearchNamesPage), so a page is full.
-- name: RecentFilesOfKind :many
WITH used AS (
    SELECT (sqlc.arg(used_ids)::bigint[])[i] AS id, (sqlc.arg(used_at)::timestamptz[])[i] AS at
    FROM generate_series(1, cardinality(sqlc.arg(used_ids)::bigint[])) AS i
), mounts AS (
    SELECT unnest(sqlc.arg(keys)::text[]) AS k, unnest(sqlc.arg(roots)::text[]) AS r
), found AS (
    SELECT f.id FROM (SELECT DISTINCT mounts.k FROM mounts) AS s
    CROSS JOIN LATERAL (SELECT e.id FROM fs_entries e WHERE e.storage_key = s.k AND NOT e.is_dir AND file_kind(e.mime) = sqlc.arg(kind)::text
                          AND lower(e.name) LIKE '%' || lower(sqlc.arg(pattern)::text) || '%'
                          AND EXISTS (SELECT 1 FROM mounts m WHERE m.k = s.k AND (m.r = '' OR e.path = m.r OR starts_with(e.path, m.r || '/')))
                          AND NOT (starts_with(s.k, 'home:') AND starts_with(e.path, sqlc.arg(notes_root)::text || '/'))
                        ORDER BY e.mtime DESC LIMIT sqlc.arg(skip)::int + sqlc.arg(lim)::int) f
    UNION
    SELECT e.id FROM used JOIN fs_entries e ON e.id = used.id
    WHERE NOT e.is_dir AND file_kind(e.mime) = sqlc.arg(kind)::text
      AND lower(e.name) LIKE '%' || lower(sqlc.arg(pattern)::text) || '%'
      AND EXISTS (SELECT 1 FROM mounts m WHERE m.k = e.storage_key AND (m.r = '' OR e.path = m.r OR starts_with(e.path, m.r || '/')))
      AND NOT (starts_with(e.storage_key, 'home:') AND starts_with(e.path, sqlc.arg(notes_root)::text || '/'))
)
SELECT e.* FROM found JOIN fs_entries e ON e.id = found.id LEFT JOIN used ON used.id = e.id
ORDER BY greatest(e.mtime, used.at) DESC, e.id DESC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(skip)::int;

-- name: EntriesByIDs :many
SELECT * FROM fs_entries WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- ------------------------------------------------------------ versions --

-- name: AddVersion :exec
INSERT INTO file_versions (file_id, version_id, size, mtime, author_id, content_hash)
VALUES ($1, $2, $3, $4, $5, sqlc.narg(content_hash)::bytea);

-- name: ListVersions :many
SELECT v.*, coalesce(u.username, '') AS author, coalesce(u.display_name, '') AS author_name FROM file_versions v LEFT JOIN users u ON u.id = v.author_id
WHERE v.file_id = $1 ORDER BY v.version_id DESC;

-- name: GetVersion :one
SELECT * FROM file_versions WHERE file_id = $1 AND version_id = $2;

-- name: DeleteVersion :exec
DELETE FROM file_versions WHERE file_id = $1 AND version_id = $2;

-- name: LabelVersion :execrows
UPDATE file_versions SET label = $3 WHERE file_id = $1 AND version_id = $2;

-- --------------------------------------------------------------- trash --

-- name: AddTrash :one
INSERT INTO trash_items (owner_key, original_path, name, is_dir, size, deleted_by) VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: ListTrash :many
SELECT * FROM trash_items WHERE owner_key = ANY(sqlc.arg(keys)::text[]) ORDER BY deleted_at DESC;

-- name: GetTrash :one
SELECT * FROM trash_items WHERE id = $1;

-- name: DeleteTrash :exec
DELETE FROM trash_items WHERE id = $1;

-- name: ExpiredTrash :many
SELECT * FROM trash_items WHERE deleted_at < $1 ORDER BY id LIMIT 500;

-- ---------------------------------------------- favourites, tags, notes --

-- name: AddFavourite :exec
INSERT INTO favourites (user_id, file_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: RemoveFavourite :exec
DELETE FROM favourites WHERE user_id = $1 AND file_id = $2;

-- The marks of listed files in one statement: one's favourites
-- ('favourite') and the kinds of their live shares (user, group, team,
-- link, email, remote), for the favourite star, the people and globe marks
-- and WebDAV's oc:share-types. Both arms are index probes per id
-- (favourites' key, shares_file).
-- name: FileMarks :many
SELECT f.file_id, 'favourite'::text AS mark FROM favourites f
WHERE f.user_id = sqlc.arg(user_id)::bigint AND f.file_id = ANY(sqlc.arg(ids)::bigint[])
UNION
SELECT s.file_id, s.share_type FROM shares s
WHERE s.file_id = ANY(sqlc.arg(ids)::bigint[]) AND (s.expires_at IS NULL OR s.expires_at > now());

-- name: AllFavourites :many
SELECT file_id FROM favourites WHERE user_id = $1;

-- The tags a person sees: those they made, and those on files in the
-- storages given, each inside the roots they see it at, with how many of
-- those files carry each. Named as they wrote it, else as it is. A whole
-- storage, a root itself and what is under a root are looked up apart, each
-- through its index: as one condition, a share from each of 199 accounts
-- read all of fs_entries. ('0' is the character after '/'; the path's
-- collation is C.) UNION counts a file seen by two ways once.
-- name: VisibleTags :many
WITH own AS (
    SELECT tag_id, name FROM tag_people WHERE user_id = sqlc.arg(user_id)::bigint
), m AS (
    SELECT unnest(sqlc.arg(keys)::text[]) AS k, unnest(sqlc.arg(roots)::text[]) AS r
), seen AS (
    SELECT v.tag_id, count(*) AS files FROM (
        SELECT f.tag_id, f.file_id FROM m JOIN fs_entries e ON e.storage_key = m.k JOIN file_tags f ON f.file_id = e.id WHERE m.r = ''
        UNION
        SELECT f.tag_id, f.file_id FROM m JOIN fs_entries e ON e.storage_key = m.k AND e.path = m.r JOIN file_tags f ON f.file_id = e.id WHERE m.r <> ''
        UNION
        SELECT f.tag_id, f.file_id FROM m JOIN fs_entries e ON e.storage_key = m.k AND e.path > m.r || '/' AND e.path < m.r || '0'
        JOIN file_tags f ON f.file_id = e.id WHERE m.r <> ''
    ) v GROUP BY v.tag_id
)
SELECT t.id, COALESCE(o.name, t.name)::text AS name, COALESCE(s.files, 0)::bigint AS files
FROM own o FULL JOIN seen s ON s.tag_id = o.tag_id JOIN tags t ON t.id = COALESCE(o.tag_id, s.tag_id)
ORDER BY lower(t.name);

-- Libraries outside these storages that hold a tagged file (those not
-- shown in Files are opened from their space).
-- name: TaggedLibraries :many
SELECT l.storage_key FROM space_libraries l
WHERE l.storage_key <> ALL(sqlc.arg(keys)::text[])
  AND EXISTS (SELECT 1 FROM fs_entries e JOIN file_tags f ON f.file_id = e.id WHERE e.storage_key = l.storage_key);

-- A tag for someone, by its name: theirs from now on, made if it is not
-- there. The answer is the same either way.
-- name: OwnTag :one
WITH made AS (
    INSERT INTO tags (name) VALUES (sqlc.arg(name)::text)
    ON CONFLICT (lower(name)) DO UPDATE SET name = tags.name RETURNING tags.id AS tag_id
)
INSERT INTO tag_people (user_id, tag_id, name) SELECT sqlc.arg(user_id)::bigint, made.tag_id, sqlc.arg(name)::text FROM made
ON CONFLICT (user_id, tag_id) DO UPDATE SET name = tag_people.name
RETURNING tag_people.tag_id, tag_people.name;

-- name: OwnTagNamed :one
SELECT tag_id, name FROM tag_people WHERE user_id = $1 AND lower(name) = lower(sqlc.arg(name)::text);

-- name: TagNames :many
SELECT id, name FROM tags WHERE id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY lower(name);

-- name: TagFile :exec
INSERT INTO file_tags (file_id, tag_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: UntagFile :one
DELETE FROM file_tags f USING tags t
WHERE f.file_id = sqlc.arg(file_id)::bigint AND t.id = f.tag_id AND lower(t.name) = lower(sqlc.arg(name)::text)
RETURNING f.tag_id;

-- Tags as the person wrote them, where they made them too.
-- name: TagsOfFiles :many
SELECT f.file_id, t.id, COALESCE(o.name, t.name)::text AS name FROM file_tags f JOIN tags t ON t.id = f.tag_id
LEFT JOIN tag_people o ON o.user_id = sqlc.arg(user_id)::bigint AND o.tag_id = t.id
WHERE f.file_id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY lower(t.name);

-- name: FilesWithTag :many
SELECT file_id FROM file_tags WHERE tag_id = $1;

-- name: AddComment :one
INSERT INTO file_comments (file_id, author_id, body) VALUES ($1, $2, $3) RETURNING *;

-- name: ListComments :many
SELECT c.*, coalesce(u.username, '') AS author, coalesce(u.display_name, '') AS author_name
FROM file_comments c LEFT JOIN users u ON u.id = c.author_id WHERE c.file_id = $1 ORDER BY c.id;

-- name: GetComment :one
SELECT * FROM file_comments WHERE id = $1;

-- name: EditComment :exec
UPDATE file_comments SET body = $2, edited_at = now() WHERE id = $1;

-- name: DeleteComment :exec
DELETE FROM file_comments WHERE id = $1;

-- name: CommentCounts :many
SELECT file_id, count(*)::bigint AS n FROM file_comments WHERE file_id = ANY(sqlc.arg(ids)::bigint[]) GROUP BY file_id;

-- ------------------------------------------------------------ activity --

-- name: AddActivity :exec
INSERT INTO activities (actor_id, action, file_id, name, path, details, user_ids) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- A person's activity, newest first. user_ids @> ARRAY[id] is what the GIN
-- index activities_users answers (= ANY(user_ids) is not), and it gives
-- Postgres the array's statistics: someone with little activity is found
-- through the index instead of by reading everyone's backwards (236 ms
-- for a new account at 300,000 rows, under 1 ms). One file's goes
-- through activities_file. The whole feed leaves out what is, or was until
-- it was deleted, in an end-to-end encrypted folder: only such things have
-- these names (files.e2eeName), and they say nothing to a reader.
-- name: ListActivity :many
SELECT a.*, coalesce(u.username, '') AS actor, coalesce(u.display_name, '') AS actor_name
FROM activities a LEFT JOIN users u ON u.id = a.actor_id
WHERE a.user_ids @> ARRAY[sqlc.arg(user_id)::bigint] AND (sqlc.arg(before_id)::bigint = 0 OR a.id < sqlc.arg(before_id)::bigint)
  AND (sqlc.narg(file_id)::bigint IS NULL OR a.file_id = sqlc.narg(file_id)::bigint)
  AND (sqlc.narg(file_id)::bigint IS NOT NULL OR a.name !~ '^[0-9a-f]{32}$'
       OR EXISTS (SELECT 1 FROM fs_entries e WHERE e.id = a.file_id AND NOT starts_with(e.storage_key, 'trash:')
                  AND NOT EXISTS (SELECT 1 FROM crypt_folders c JOIN fs_entries r ON r.id = c.entry_id
                                  WHERE c.mode = 'e2ee' AND r.storage_key = e.storage_key AND (r.path = '' OR starts_with(e.path, r.path || '/')))))
ORDER BY a.id DESC LIMIT sqlc.arg(lim);

-- Whether the database lists anything kept in the primary store (people's
-- files, team folders, libraries): asked once at start, before a store
-- with no mark is taken for the store (files storemark.go). It stops at
-- the first such row.
-- name: PrimaryStoreListed :one
SELECT EXISTS (SELECT 1 FROM fs_entries
               WHERE path <> '' AND (starts_with(storage_key, 'home:') OR starts_with(storage_key, 'tf:') OR starts_with(storage_key, 'lib:')));

-- -------------------------------------------------------------- mounts --

-- Shares that reach a person: to them, their groups or their teams, with
-- where each appears for them (NULL until first seen). Read with the
-- mounts on every request. The three ways in are a union, each through
-- its own index (shares_user, shares_group, shares_team): written as one
-- OR, Postgres could not use them, guessed thousands of rows and joined
-- the whole of fs_entries (65 ms at 5,000 shares and 130,000 entries,
-- 4 ms as a union; docs/performance.md, "The database at scale"). A
-- share of something in the trash reaches nobody until it is restored
-- (its storage, "trash:<id>", is no one's to mount). Read through
-- files.SharesFor, which leaves out those whose maker's own access ended.
-- name: SharesForUser :many
SELECT s.id, s.owner_id, s.file_id, s.share_type, s.permissions, s.created_at, s.auto_place, e.storage_key, e.path AS item_path, e.name AS item_name, e.is_dir,
       e.mime, e.size, e.mtime, o.username AS owner_name, o.display_name AS owner_display,
       -- Whose files these are (a reshare's maker is not): the person
       -- whose quota the writes count against, for the sync API's owner.
       coalesce(so.username, '')::text AS storage_owner_name, coalesce(so.display_name, '')::text AS storage_owner_display,
       m.path AS mount_path, coalesce(m.hidden, false) AS hidden,
       -- The recipient keeps shares waiting until they add them
       -- (share_prefs); the same for every row, worked out once.
       coalesce((SELECT p.add_manually FROM share_prefs p WHERE p.user_id = sqlc.arg(user_id)::bigint), false)::boolean AS add_manually
FROM (SELECT x.id FROM shares x WHERE x.with_user_id = sqlc.arg(user_id)::bigint
      UNION SELECT x.id FROM shares x JOIN group_members gm ON gm.group_id = x.with_group_id WHERE gm.user_id = sqlc.arg(user_id)::bigint
      UNION SELECT x.id FROM shares x JOIN team_members tm ON tm.team_id = x.with_team_id WHERE tm.user_id = sqlc.arg(user_id)::bigint) r
JOIN shares s ON s.id = r.id
JOIN fs_entries e ON e.id = s.file_id
JOIN users o ON o.id = s.owner_id
-- By the users key: the id taken from the storage key (only for home:
-- storages, so the cast never meets another form).
LEFT JOIN users so ON starts_with(e.storage_key, 'home:') AND so.id = CASE WHEN starts_with(e.storage_key, 'home:')
                                                                    THEN substr(e.storage_key, 6)::bigint END
LEFT JOIN share_mounts m ON m.share_id = s.id AND m.user_id = sqlc.arg(user_id)::bigint
WHERE s.owner_id <> sqlc.arg(user_id)::bigint AND (s.expires_at IS NULL OR s.expires_at > now())
  AND NOT starts_with(e.storage_key, 'trash:')
  -- Their own file, shared on to a group they are in: they have it.
  AND e.storage_key <> 'home:' || sqlc.arg(user_id)::bigint::text
ORDER BY s.id;

-- What shares of things that are not their maker's own rest on (files
-- standing.go). Each is followed up from its maker, through the shares
-- that give them the item or a folder above it with the right to share
-- on, to those shares' makers and so on: a row for everyone on the way
-- whose own it is (their home) or may be (a library: Spaces says), with
-- the rights that come down that way. Not followed: a share run out, one
-- its recipient left, a maker who is switched off. UNION drops a place
-- met before, so shares in a circle end, and hold nothing up. LATERAL
-- with OFFSET 0 keeps each step to its folders' keys and shares_file.
-- name: ShareSources :many
WITH RECURSIVE up AS (
    SELECT s.id AS share_id, s.owner_id AS maker, e.storage_key, e.path, s.permissions
    FROM shares s JOIN fs_entries e ON e.id = s.file_id JOIN users o ON o.id = s.owner_id
    WHERE s.id = ANY(sqlc.arg(ids)::bigint[]) AND o.disabled_at IS NULL
  UNION
    SELECT up.share_id, y.owner_id, up.storage_key, y.path, up.permissions & y.permissions
    FROM up CROSS JOIN LATERAL (
        SELECT s.owner_id, a.path, s.permissions
        FROM fs_entries a JOIN shares s ON s.file_id = a.id JOIN users o ON o.id = s.owner_id
        WHERE a.storage_key = up.storage_key
          AND a.path = ANY(ARRAY(SELECT array_to_string((string_to_array(up.path, '/'))[1:n], '/')
                                 FROM generate_series(1, cardinality(string_to_array(up.path, '/'))) n))
          AND s.permissions & 16 = 16 AND (s.expires_at IS NULL OR s.expires_at > now()) AND o.disabled_at IS NULL
          AND (s.with_user_id = up.maker
               OR s.with_group_id IN (SELECT gm.group_id FROM group_members gm WHERE gm.user_id = up.maker)
               OR s.with_team_id IN (SELECT tm.team_id FROM team_members tm WHERE tm.user_id = up.maker))
          AND NOT EXISTS (SELECT 1 FROM share_mounts m WHERE m.share_id = s.id AND m.user_id = up.maker AND m.hidden)
        OFFSET 0) y
    WHERE up.storage_key <> 'home:' || up.maker::text
)
SELECT DISTINCT up.share_id, up.maker, up.storage_key, up.permissions FROM up
WHERE up.storage_key = 'home:' || up.maker::text OR starts_with(up.storage_key, 'lib:') OR starts_with(up.storage_key, 'tf:');

-- name: SetShareMount :exec
INSERT INTO share_mounts (share_id, user_id, path, hidden) VALUES ($1, $2, $3, $4)
ON CONFLICT (share_id, user_id) DO UPDATE SET path = EXCLUDED.path, hidden = EXCLUDED.hidden;

-- A share takes the place another share of the same item left recorded
-- for the person (one that no longer reaches them), so the item stays
-- where it was. No row when there is none.
-- name: TakeShareMount :one
UPDATE share_mounts m SET share_id = sqlc.arg(share_id)::bigint
WHERE m.user_id = sqlc.arg(user_id)::bigint AND NOT m.hidden AND m.path <> ''
  AND m.share_id = (SELECT o.id FROM shares o JOIN share_mounts om ON om.share_id = o.id AND om.user_id = sqlc.arg(user_id)::bigint AND NOT om.hidden AND om.path <> ''
                    WHERE o.file_id = sqlc.arg(file_id)::bigint AND o.id <> sqlc.arg(share_id)::bigint ORDER BY o.id LIMIT 1)
  AND NOT EXISTS (SELECT 1 FROM share_mounts x WHERE x.share_id = sqlc.arg(share_id)::bigint AND x.user_id = sqlc.arg(user_id)::bigint)
RETURNING m.path;

-- name: ForgetShareMounts :exec
DELETE FROM share_mounts WHERE user_id = $1 AND share_id = ANY(sqlc.arg(share_ids)::bigint[]);

-- Where a person's libraries and external storages sit (mount_points).
-- name: MountPointsOfUser :many
SELECT storage_key, path FROM mount_points WHERE user_id = $1;

-- name: SetMountPoint :exec
INSERT INTO mount_points (user_id, storage_key, path) VALUES ($1, $2, $3)
ON CONFLICT (user_id, storage_key) DO UPDATE SET path = EXCLUDED.path;

-- name: DeleteMountPoint :exec
DELETE FROM mount_points WHERE user_id = $1 AND storage_key = $2;

-- name: SetRemoteMountPath :exec
UPDATE remote_shares SET mount_path = $2 WHERE id = $1;

-- Whether a mount of the person is recorded at path of their home (no
-- leading slash): the first, cheap look of a write that takes a name
-- there (docs/sync-api.md section 4, changelog (o)). Each part goes in
-- by its user_id index; a hit is confirmed against the mount table,
-- since a recorded place can outlive the mount (a share withdrawn from
-- a group the person left keeps its row).
-- name: MountNameHeld :one
SELECT coalesce(EXISTS (SELECT 1 FROM share_mounts m WHERE m.user_id = sqlc.arg(user_id)::bigint AND NOT m.hidden
                 AND trim(both '/' from m.path) = sqlc.arg(path)::text)
    OR EXISTS (SELECT 1 FROM remote_shares r WHERE r.user_id = sqlc.arg(user_id)::bigint AND r.accepted
                 AND trim(both '/' from r.mount_path) = sqlc.arg(path)::text)
    OR EXISTS (SELECT 1 FROM mount_points p WHERE p.user_id = sqlc.arg(user_id)::bigint AND p.path = sqlc.arg(path)::text), false)::bool AS held;

-- Which of these paths of a storage have an entry: the mount table's
-- look for mounts that sit on a home entry's name (made before changelog
-- (o)), one statement per build.
-- name: PathsWithEntries :many
SELECT path FROM fs_entries WHERE storage_key = $1 AND path = ANY(sqlc.arg(paths)::text[]);

-- The outside storages in a person's tree: their own, and the admin's
-- (no owner) offered to everyone or to a group of theirs. A guest sees
-- only what is shared with them (00001_accounts.sql), so never an admin's
-- storage, also not one "offered to everyone": everyone is the members.
-- name: ExternalMountsOfUser :many
SELECT * FROM external_mounts
WHERE owner_id = sqlc.arg(user_id)::bigint
   OR (owner_id IS NULL
       AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = sqlc.arg(user_id)::bigint AND u.kind = 'guest')
       AND (cardinality(group_ids) = 0
       OR group_ids && ARRAY(SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint)))
ORDER BY lower(name);

-- name: AcceptedRemoteShares :many
SELECT * FROM remote_shares WHERE user_id = $1 AND accepted ORDER BY id;

-- Who a change at an item concerns, beyond the storage's own people: the
-- people it, or a folder above it, is shared with, and who shared it.
-- rests_on is the share when it is not of its maker's own files, so it
-- counts only while its maker has it (files standing.go), else 0.
-- name: ShareAudience :many
SELECT DISTINCT x.uid::bigint, (CASE WHEN e.storage_key = 'home:' || s.owner_id::text THEN 0 ELSE s.id END)::bigint AS rests_on
FROM (
    SELECT t.id, t.with_user_id AS uid FROM shares t WHERE t.file_id = ANY(sqlc.arg(ids)::bigint[]) AND t.with_user_id IS NOT NULL
    UNION SELECT t.id, gm.user_id FROM shares t JOIN group_members gm ON gm.group_id = t.with_group_id WHERE t.file_id = ANY(sqlc.arg(ids)::bigint[])
    UNION SELECT t.id, tm.user_id FROM shares t JOIN team_members tm ON tm.team_id = t.with_team_id WHERE t.file_id = ANY(sqlc.arg(ids)::bigint[])
    UNION SELECT t.id, t.owner_id FROM shares t WHERE t.file_id = ANY(sqlc.arg(ids)::bigint[])
) x JOIN shares s ON s.id = x.id JOIN fs_entries e ON e.id = s.file_id
WHERE x.uid IS NOT NULL;

-- Who a change in a space's library concerns (activity, open tabs): the
-- people, groups' and teams' members named by the library's scope (its
-- own or its space's) with at least a level there. Everyone-grants are
-- left out: a change is not news to every account.
-- name: LibraryAudience :many
SELECT DISTINCT x.uid::bigint FROM (
    SELECT g.principal_id AS uid FROM acl_grants g
          WHERE g.scope_id = sqlc.arg(scope_id)::bigint AND g.kind = 'user' AND g.level >= sqlc.arg(min_level)::smallint
    UNION SELECT gm.user_id FROM acl_grants g JOIN group_members gm ON gm.group_id = g.principal_id
          WHERE g.scope_id = sqlc.arg(scope_id)::bigint AND g.kind = 'group' AND g.level >= sqlc.arg(min_level)::smallint
    UNION SELECT tm.user_id FROM acl_grants g JOIN team_members tm ON tm.team_id = g.principal_id
          WHERE g.scope_id = sqlc.arg(scope_id)::bigint AND g.level >= sqlc.arg(min_level)::smallint
            AND (g.kind = 'team' OR (g.kind = 'team_admins' AND tm.role IN ('owner', 'admin')))
) x;

-- name: GetExternalMount :one
SELECT * FROM external_mounts WHERE id = $1;

-- name: EntryIDsAt :many
SELECT id FROM fs_entries WHERE storage_key = $1 AND path = ANY(sqlc.arg(paths)::text[]);

-- name: SetUserQuota :execrows
UPDATE users SET quota_bytes = $2 WHERE id = $1 AND kind <> 'remote';

-- auto_place: placed in its recipients' files when first seen (shares
-- from before step S6; internal/shares makes new ones with false).
-- name: CreateShareRow :one
INSERT INTO shares (owner_id, file_id, share_type, with_user_id, with_group_id, with_team_id, with_text, permissions,
                    token, password_hash, expires_at, download_limit, hide_download, label, note, auto_place)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
RETURNING *;

-- A whole storage goes (an account, a team folder, an external mount, a
-- library, an emptied trash item): its rows, its feed markers and policy
-- items, and the intents of unfinished operations in it (which could never
-- be finished once its rows and bytes are gone; recovery would try every
-- minute). Its
-- feed head row stays (fs_feed_heads says why).
-- name: DeleteStorageEntries :exec
WITH gone AS (DELETE FROM fs_gone WHERE fs_gone.storage_key = $1),
     policy AS (DELETE FROM fs_policy_events WHERE fs_policy_events.storage_key = $1),
     intents AS (DELETE FROM fs_intents WHERE fs_intents.key_a = $1 OR fs_intents.key_b = $1)
DELETE FROM fs_entries WHERE fs_entries.storage_key = $1;

-- name: StorageRootSize :one
SELECT coalesce((SELECT size FROM fs_entries WHERE storage_key = $1 AND path = ''), 0)::bigint;

-- name: CreateExternalMount :one
INSERT INTO external_mounts (owner_id, name, kind, params, read_only, group_ids) VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: UpdateExternalMount :exec
UPDATE external_mounts SET name = $2, params = $3, read_only = $4, group_ids = $5 WHERE id = $1;

-- name: SetExternalSecret :exec
UPDATE external_mounts SET secret_enc = $2 WHERE id = $1;

-- name: DeleteExternalMount :exec
DELETE FROM external_mounts WHERE id = $1;

-- name: ListExternalMounts :many
SELECT * FROM external_mounts WHERE (sqlc.narg(owner_id)::bigint IS NULL AND owner_id IS NULL) OR owner_id = sqlc.narg(owner_id)::bigint ORDER BY lower(name);

-- name: DetachEntry :exec
UPDATE fs_entries SET parent_id = NULL WHERE id = $1;

-- name: EntryIDsOfStorage :many
SELECT id FROM fs_entries WHERE storage_key = $1;

-- ------------------------------------------- recording an operation --
-- The statements of a recording transaction (docs/sync-server.md section
-- 5): run under the hold of the place, after the bytes are at it.

-- A file's row after its content was written: exactly this size, time,
-- hash and a new etag, with the storage's next number, taken in this one
-- statement (the transaction's last on fs_entries, so the head row is
-- locked only until the commit). The execute bit is set when given and
-- kept otherwise. Entries in the trash take no numbers.
-- Lock order (feed.go): the entry's own row (cur) before the head (num),
-- which reads cur so that Postgres takes them in that order.
-- name: PutFile :one
WITH cur AS (
    SELECT c.id FROM fs_entries c WHERE c.storage_key = sqlc.arg(storage_key)::text AND c.path = sqlc.arg(path)::text FOR UPDATE
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) SELECT sqlc.arg(storage_key)::text, 1
    FROM (SELECT count(*) FROM cur) AS locked
    WHERE NOT starts_with(sqlc.arg(storage_key)::text, 'trash:')
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.seq
)
INSERT INTO fs_entries (storage_key, path, parent_id, name, is_dir, size, mtime, etag, mime, content_hash, exec, change_seq)
VALUES (sqlc.arg(storage_key)::text, sqlc.arg(path)::text, sqlc.narg(parent_id)::bigint, sqlc.arg(name)::text, false,
        sqlc.arg(size)::bigint, sqlc.arg(mtime)::timestamptz, sqlc.arg(etag)::text, sqlc.arg(mime)::text,
        sqlc.narg(content_hash)::bytea, coalesce(sqlc.narg(exec)::boolean, false), coalesce((SELECT seq FROM num), 0))
ON CONFLICT (storage_key, path) DO UPDATE SET
    size = EXCLUDED.size,
    mtime = EXCLUDED.mtime,
    etag = EXCLUDED.etag,
    mime = EXCLUDED.mime,
    content_hash = EXCLUDED.content_hash,
    exec = coalesce(sqlc.narg(exec)::boolean, fs_entries.exec),
    change_seq = coalesce((SELECT seq FROM num), fs_entries.change_seq),
    updated_at = now()
RETURNING *;

-- A file's time and execute bit changed, nothing else: a new etag and the
-- storage's next number in one statement.
-- name: SetFileMeta :one
WITH e AS (
    SELECT id, storage_key FROM fs_entries WHERE id = sqlc.arg(id)::bigint AND NOT is_dir FOR UPDATE
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) SELECT e.storage_key, 1 FROM e WHERE NOT starts_with(e.storage_key, 'trash:')
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.seq
)
UPDATE fs_entries f SET mtime = sqlc.arg(mtime)::timestamptz, exec = sqlc.arg(exec)::boolean, etag = sqlc.arg(etag)::text,
    change_seq = coalesce((SELECT seq FROM num), f.change_seq), updated_at = now()
FROM e WHERE f.id = e.id
RETURNING f.*;

-- Whether anything at or below a folder has a number above seq: the
-- condition of a folder's delete (docs/sync-api.md 9.7).
-- name: ChangedSince :one
SELECT EXISTS (
    SELECT 1 FROM fs_entries
    WHERE storage_key = sqlc.arg(storage_key)::text
      AND (path = sqlc.arg(path)::text OR starts_with(path, sqlc.arg(path)::text || '/'))
      AND change_seq > sqlc.arg(seq)::bigint
);

-- A trash item's id, reserved before the item exists: the intent of a
-- delete or a replacing move names where the bytes go.
-- name: ReserveTrashID :one
SELECT nextval(pg_get_serial_sequence('trash_items', 'id'))::bigint;

-- name: AddTrashAs :one
INSERT INTO trash_items (id, owner_key, original_path, name, is_dir, size, deleted_by)
OVERRIDING SYSTEM VALUE
VALUES (sqlc.arg(id)::bigint, sqlc.arg(owner_key)::text, sqlc.arg(original_path)::text, sqlc.arg(name)::text,
        sqlc.arg(is_dir)::boolean, sqlc.arg(size)::bigint, sqlc.narg(deleted_by)::bigint)
RETURNING *;

-- name: OwnFilesUnder :many
-- A storage's files under a folder (personal backups walk them) (all of it for ''), with what a copy
-- needs, in pages by id.
SELECT id, path, etag, size, mtime FROM fs_entries
WHERE storage_key = sqlc.arg(storage_key)::text AND NOT is_dir AND id > sqlc.arg(after)
  AND (sqlc.arg(prefix)::text = '' OR path = sqlc.arg(prefix)::text
       OR left(path, length(sqlc.arg(prefix)::text) + 1) = sqlc.arg(prefix)::text || '/')
ORDER BY id LIMIT sqlc.arg(lim);

-- What one storage's files take, kind by kind (Home's storage meter;
-- internal/files usage.go, which keeps the answer per storage version).
-- The kinds are named here and nowhere else in the database.
-- name: StorageUsageByKind :many
SELECT (CASE
        WHEN mime LIKE 'image/%' THEN 'pictures'
        WHEN mime LIKE 'video/%' THEN 'video'
        WHEN mime LIKE 'audio/%' THEN 'audio'
        WHEN mime = 'application/pdf' OR mime LIKE 'text/%' OR mime LIKE 'application/vnd.openxmlformats-officedocument.%'
            OR mime LIKE 'application/vnd.oasis.opendocument.%'
            OR mime IN ('application/msword', 'application/vnd.ms-excel', 'application/vnd.ms-powerpoint', 'application/rtf') THEN 'documents'
        ELSE 'other' END)::text AS kind,
    count(*)::bigint AS files, coalesce(sum(size), 0)::bigint AS bytes
FROM fs_entries WHERE storage_key = $1 AND NOT is_dir
GROUP BY 1;

-- A storage's version: its feed's epoch and last number, which change
-- with every change a sync client sees (sizes, names, contents).
-- name: StorageVersion :one
SELECT coalesce((SELECT epoch || ':' || seq FROM fs_feed_heads WHERE storage_key = $1), '')::text;

-- Where one mount of a person is recorded now (inside the hold that
-- places it: another table built at once may have placed it meanwhile).
-- name: MountPointOf :one
SELECT coalesce((SELECT path FROM mount_points WHERE user_id = $1 AND storage_key = $2), '')::text;

-- name: ShareMountOf :one
SELECT coalesce((SELECT path FROM share_mounts WHERE share_id = $1 AND user_id = $2 AND NOT hidden), '')::text;

-- name: RemoteMountOf :one
SELECT coalesce((SELECT mount_path FROM remote_shares WHERE id = $1), '')::text;

-- A folder's time, set as given (a copy from another server keeps the
-- folder's own time): the row only, with the storage's next change
-- number. A folder's time on the backend is never compared (agrees).
-- name: SetDirTime :one
WITH e AS (
    SELECT id, storage_key FROM fs_entries WHERE id = sqlc.arg(id)::bigint AND is_dir FOR UPDATE
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) SELECT e.storage_key, 1 FROM e WHERE NOT starts_with(e.storage_key, 'trash:')
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.seq
)
UPDATE fs_entries f SET mtime = sqlc.arg(mtime)::timestamptz, change_seq = coalesce((SELECT seq FROM num), f.change_seq), updated_at = now()
FROM e WHERE f.id = e.id
RETURNING f.*;
