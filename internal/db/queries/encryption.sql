-- At-rest owner keys (internal/atrest).

-- name: CurrentCryptKey :one
SELECT * FROM crypt_keys WHERE owner = $1 AND retired_at IS NULL;

-- name: CryptKeyByID :one
SELECT * FROM crypt_keys WHERE id = $1;

-- name: AddCryptKey :exec
INSERT INTO crypt_keys (id, owner, sealed) VALUES ($1, $2, $3);

-- name: RetireCryptKeys :exec
UPDATE crypt_keys SET retired_at = now() WHERE owner = $1 AND retired_at IS NULL;

-- name: CryptKeyOwnerExists :one
SELECT EXISTS (SELECT 1 FROM crypt_keys WHERE owner = $1);

-- name: CryptKeyOwners :many
SELECT id, owner FROM crypt_keys;

-- name: StoredFilesAfter :many
-- The files of the primary store by id, a page at a time, with their
-- versions and the storage they belong to (a trash item's: the one it
-- was deleted from).
SELECT e.id, e.storage_key, e.path, coalesce(t.owner_key, e.storage_key)::text AS home,
       ARRAY(SELECT v.version_id FROM file_versions v WHERE v.file_id = e.id)::bigint[] AS versions
FROM fs_entries e
LEFT JOIN trash_items t ON t.id = CASE WHEN starts_with(e.storage_key, 'trash:') THEN substr(e.storage_key, 7)::bigint END
WHERE e.id > sqlc.arg(after)::bigint AND NOT e.is_dir AND split_part(e.storage_key, ':', 1) IN ('home', 'tf', 'lib', 'trash')
ORDER BY e.id LIMIT 500;

-- name: LibraryStorages :many
SELECT storage_key FROM space_libraries;

-- Encrypted folders (internal/files, encryption.go).

-- name: CryptFoldersOfStorage :many
-- Every encrypted folder of one storage, with where it is now.
SELECT c.entry_id, c.mode, c.state, c.done, c.total, e.path
FROM crypt_folders c JOIN fs_entries e ON e.id = c.entry_id
WHERE e.storage_key = $1;

-- name: CryptFolder :one
SELECT * FROM crypt_folders WHERE entry_id = $1;

-- name: SetCryptFolder :exec
INSERT INTO crypt_folders (entry_id, mode, state, set_by, done, total) VALUES ($1, $2, $3, $4, 0, 0)
ON CONFLICT (entry_id) DO UPDATE SET mode = EXCLUDED.mode, state = EXCLUDED.state, set_by = EXCLUDED.set_by,
    set_at = now(), done = 0, total = 0;

-- name: SetCryptFolderState :exec
UPDATE crypt_folders SET state = $2 WHERE entry_id = $1;

-- name: SetCryptFolderProgress :exec
UPDATE crypt_folders SET done = $2, total = $3 WHERE entry_id = $1;

-- name: DeleteCryptFolder :exec
DELETE FROM crypt_folders WHERE entry_id = $1;

-- name: CryptFoldersBelow :many
-- Encrypted folders strictly inside a folder (to merge into a new parent).
SELECT c.entry_id, c.mode FROM crypt_folders c JOIN fs_entries e ON e.id = c.entry_id
WHERE e.storage_key = sqlc.arg(storage_key)::text
  AND (sqlc.arg(path)::text = '' OR starts_with(e.path, sqlc.arg(path)::text || '/'))
  AND e.path <> sqlc.arg(path)::text;

-- name: CryptFolderCounts :one
-- For the admin screen.
SELECT count(*) FILTER (WHERE mode = 'rest')::bigint AS rest,
       count(*) FILTER (WHERE mode = 'e2ee')::bigint AS e2ee,
       count(*) FILTER (WHERE state <> 'on')::bigint AS converting
FROM crypt_folders;

-- name: FilesBelow :many
-- The files under a folder of one storage (a conversion walks them).
SELECT id, path FROM fs_entries
WHERE storage_key = sqlc.arg(storage_key)::text AND NOT is_dir
  AND (sqlc.arg(path)::text = '' OR path = sqlc.arg(path)::text
       OR starts_with(path, sqlc.arg(path)::text || '/'))
ORDER BY path;

-- name: VersionIDsOf :many
SELECT version_id FROM file_versions WHERE file_id = $1;

-- name: TrashOfOwner :many
SELECT id, is_dir FROM trash_items WHERE owner_key = $1;

-- End to end: people's keys and folder metadata (internal/e2ee).

-- name: CryptIdentity :one
SELECT * FROM crypt_identities WHERE user_id = $1;

-- name: CryptPublicByUsername :one
SELECT u.id, u.username, i.public_bundle, i.fingerprint FROM crypt_identities i JOIN users u ON u.id = i.user_id
WHERE lower(u.username) = lower($1);

-- name: PutCryptIdentity :execrows
-- No row: there are keys already, and they are not to be replaced (decided
-- here, so of two first set-ups at once only one is stored).
INSERT INTO crypt_identities (user_id, public_bundle, fingerprint, sealed_private, pass_wrap, recovery_wrap)
VALUES (@user_id, @public_bundle, @fingerprint, @sealed_private, @pass_wrap, @recovery_wrap)
ON CONFLICT (user_id) DO UPDATE SET public_bundle = EXCLUDED.public_bundle, fingerprint = EXCLUDED.fingerprint,
    sealed_private = EXCLUDED.sealed_private, pass_wrap = EXCLUDED.pass_wrap, recovery_wrap = EXCLUDED.recovery_wrap,
    updated_at = now()
WHERE @replace::boolean;

-- name: SetCryptPassWrap :execrows
-- A new passphrase: only the wrap of the account key changes.
UPDATE crypt_identities SET pass_wrap = $2, updated_at = now() WHERE user_id = $1 AND fingerprint = $3;

-- name: DeleteCryptIdentity :exec
DELETE FROM crypt_identities WHERE user_id = $1;

-- name: CryptMetadata :one
SELECT * FROM crypt_metadata WHERE entry_id = $1;

-- name: LockCryptMetadata :one
-- A folder's metadata, held until the transaction ends: a link made and a
-- new generation stored at once go one after the other, so no link of the
-- old one stays.
SELECT envelope FROM crypt_metadata WHERE entry_id = $1 FOR UPDATE;

-- name: InsertCryptMetadata :exec
INSERT INTO crypt_metadata (entry_id, counter, envelope, updated_by, signer_public) VALUES ($1, $2, $3, $4, $5);

-- name: UpdateCryptMetadata :one
-- Only the next counter replaces the stored one (the count of rows
-- changed: 0 when another write came first). In the same statement, the
-- folder's end-to-end links made under an older generation than the
-- new metadata's go: a new folder key shuts out whoever was removed,
-- and a link must not outlive it.
WITH upd AS (
    UPDATE crypt_metadata SET counter = sqlc.arg(counter), envelope = sqlc.arg(envelope), updated_by = sqlc.arg(updated_by),
        signer_public = sqlc.arg(signer_public), updated_at = now()
    WHERE crypt_metadata.entry_id = sqlc.arg(folder) AND crypt_metadata.counter = sqlc.arg(counter)::bigint - 1
    RETURNING crypt_metadata.entry_id
), gone AS (
    DELETE FROM e2ee_links WHERE folder_id IN (SELECT upd.entry_id FROM upd) AND gen < sqlc.arg(gen)::bigint
)
SELECT count(*) FROM upd;

-- name: CryptMetadataWithLinks :one
-- An end-to-end folder's metadata with its links, in one statement (what
-- a member's device needs to seal a link's manifest again after a
-- change: elinks.Keep's fields).
SELECT m.counter, m.envelope, m.signer_public,
    coalesce((SELECT jsonb_agg(jsonb_build_object('id', l.id, 'token', l.token, 'entry', l.entry_id, 'name', e.name, 'gen', l.gen,
        'dir', l.is_dir, 'keep', translate(encode(l.keep, 'base64'), E'\n', '')) ORDER BY l.id)
      FROM e2ee_links l JOIN fs_entries e ON e.id = l.entry_id WHERE l.folder_id = m.entry_id), '[]'::jsonb)::jsonb AS links
FROM crypt_metadata m WHERE m.entry_id = $1;

-- name: DeleteCryptKeys :exec
-- An owner's at-rest keys, once their storage is gone: nothing sealed
-- with them can be opened any more, even from an old backup. They stay
-- while the storage holds a file (again), or its trash an item.
DELETE FROM crypt_keys WHERE owner = $1
  AND NOT EXISTS (SELECT 1 FROM fs_entries e WHERE e.storage_key = $1 AND NOT e.is_dir)
  AND NOT EXISTS (SELECT 1 FROM trash_items t WHERE t.owner_key = $1);
