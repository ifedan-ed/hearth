-- The change feed of the sync engine (docs/sync-api.md 6). Written by the
-- file cache's writers (internal/files, feed.go and cache.go), read by
-- internal/changes. Numbers are always taken after the rows they number
-- were changed and locked, in the same transaction, so a storage's head
-- row is held only until that transaction commits.

-- ------------------------------------------------------------- writing --

-- Takes n numbers of a storage and returns the last; the first is
-- last - n + 1. Makes the storage's head row (with a new epoch) when it is
-- the storage's first.
-- name: TakeSeqs :one
INSERT INTO fs_feed_heads AS h (storage_key, seq) VALUES (sqlc.arg(storage_key)::text, sqlc.arg(n)::bigint)
ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + sqlc.arg(n)::bigint
RETURNING h.seq;

-- The entry and every folder above it, nearest first, by parent links
-- (the tree clients hold): a marker's chain.
-- name: EntryChain :one
WITH RECURSIVE up AS (
    SELECT e.id, e.parent_id, 0 AS depth FROM fs_entries e WHERE e.id = sqlc.arg(id)::bigint
    UNION ALL
    SELECT p.id, p.parent_id, up.depth + 1 FROM fs_entries p JOIN up ON p.id = up.parent_id WHERE up.depth < 256
)
SELECT coalesce(array_agg(id ORDER BY depth), '{}')::bigint[] FROM up;

-- name: AddGone :exec
INSERT INTO fs_gone (storage_key, seq, entry_id, reason, before_chain, after_chain)
VALUES (sqlc.arg(storage_key)::text, sqlc.arg(seq)::bigint, sqlc.arg(entry_id)::bigint, sqlc.arg(reason)::text,
        sqlc.arg(before_chain)::bigint[], sqlc.arg(after_chain)::bigint[]);

-- Gives an entry its number; placed also records it as where the entry was
-- last put by a move or a restore.
-- name: StampEntry :exec
UPDATE fs_entries SET change_seq = sqlc.arg(seq)::bigint,
    placed_seq = CASE WHEN sqlc.arg(placed)::boolean THEN sqlc.arg(seq)::bigint ELSE placed_seq END
WHERE id = sqlc.arg(id)::bigint;

-- A moved entry's new place inside its storage, with the storage's next
-- number as its number and as where it was placed, in one statement
-- (taken after the move's rows were locked). Gives the number.
-- name: PlaceEntry :one
WITH num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) VALUES (sqlc.arg(storage_key)::text, 1)
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.seq
)
UPDATE fs_entries f SET parent_id = sqlc.arg(parent_id)::bigint, name = sqlc.arg(name)::text, etag = sqlc.arg(etag)::text,
    change_seq = num.seq, placed_seq = num.seq
FROM num WHERE f.id = sqlc.arg(id)::bigint
RETURNING num.seq;

-- Numbers entries one after another, in id order, from first: what
-- crossed into another storage (each number is per storage).
-- name: RenumberEntries :exec
UPDATE fs_entries f SET change_seq = sqlc.arg(first)::bigint + r.n - 1
FROM (SELECT x.id, row_number() OVER (ORDER BY x.id) AS n FROM unnest(sqlc.arg(ids)::bigint[]) AS x(id)) r
WHERE f.id = r.id;

-- One entry's next number, for a change outside the cache's own columns
-- (a folder's encryption, its end-to-end metadata). Nothing in the trash.
-- name: NumberEntry :one
WITH e AS (
    SELECT id, storage_key FROM fs_entries WHERE id = sqlc.arg(id)::bigint FOR UPDATE
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) SELECT e.storage_key, 1 FROM e WHERE NOT starts_with(e.storage_key, 'trash:')
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.storage_key, h.seq
)
UPDATE fs_entries f SET change_seq = num.seq FROM num WHERE f.id = sqlc.arg(id)::bigint
RETURNING num.storage_key, num.seq;

-- A file's execute bit, numbered when it changes (same statement).
-- name: SetEntryExec :one
WITH e AS (
    SELECT id, storage_key FROM fs_entries
    WHERE id = sqlc.arg(id)::bigint AND NOT is_dir AND exec <> sqlc.arg(exec)::boolean FOR UPDATE
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) SELECT e.storage_key, 1 FROM e WHERE NOT starts_with(e.storage_key, 'trash:')
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.seq
)
UPDATE fs_entries f SET exec = sqlc.arg(exec)::boolean, etag = sqlc.arg(etag)::text,
    change_seq = coalesce((SELECT seq FROM num), f.change_seq)
FROM e WHERE f.id = e.id
RETURNING f.*;

-- A hash found by the background job: stored only while the entry is as
-- it was when its bytes were read (same etag, size and mtime, hash still
-- unknown), with the storage's next number and the same etag (a hash
-- becoming known is no change of content).
-- name: SetFoundHash :one
WITH e AS (
    SELECT id, storage_key FROM fs_entries
    WHERE id = sqlc.arg(id)::bigint AND NOT is_dir AND content_hash IS NULL
      AND etag = sqlc.arg(etag)::text AND size = sqlc.arg(size)::bigint AND mtime = sqlc.arg(mtime)::timestamptz
    FOR UPDATE
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq) SELECT e.storage_key, 1 FROM e WHERE NOT starts_with(e.storage_key, 'trash:')
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.storage_key, h.seq
)
UPDATE fs_entries f SET content_hash = sqlc.arg(content_hash)::bytea, change_seq = coalesce((SELECT seq FROM num), f.change_seq)
FROM e WHERE f.id = e.id
RETURNING f.storage_key, f.change_seq;

-- Files whose hash is not known yet, of the storages the job may read,
-- after an id (the job walks them in id order and starts again at 0).
-- name: UnhashedFiles :many
SELECT id, storage_key, path, size, mtime, etag FROM fs_entries
WHERE content_hash IS NULL AND NOT is_dir AND id > sqlc.arg(after)::bigint
  AND split_part(storage_key, ':', 1) = ANY(sqlc.arg(kinds)::text[])
ORDER BY id LIMIT sqlc.arg(lim);

-- name: UnhashedCount :one
SELECT count(*)::bigint FROM fs_entries
WHERE content_hash IS NULL AND NOT is_dir AND split_part(storage_key, ':', 1) = ANY(sqlc.arg(kinds)::text[]);

-- ------------------------------------------------------------- reading --
-- internal/changes reads a page in one REPEATABLE READ snapshot: the head
-- first, then entries and markers up to it, so a page never shows half of
-- a transaction and never a number above its own cursor.

-- A storage's head row, made (number 0, a new epoch) if it has none yet:
-- a mount's first listing hands out a cursor before anything was numbered.
-- name: EnsureHead :exec
INSERT INTO fs_feed_heads (storage_key) VALUES ($1) ON CONFLICT (storage_key) DO NOTHING;

-- name: GetHead :one
SELECT * FROM fs_feed_heads WHERE storage_key = $1;

-- name: HeadsOf :many
SELECT * FROM fs_feed_heads WHERE storage_key = ANY(sqlc.arg(keys)::text[]);

-- How many distinct epochs of these are some storage's present epoch (a
-- write's early check, files.CheckEpochs).
-- name: CountPresentEpochs :one
SELECT count(DISTINCT epoch)::bigint FROM fs_feed_heads WHERE epoch = ANY(sqlc.arg(epochs)::text[]);

-- name: AllHeads :many
SELECT * FROM fs_feed_heads ORDER BY storage_key;

-- Entries of one mount (root_path, less the subtrees of the person's other
-- mount roots inside it, `nested`) with numbers in (after, upto], oldest
-- first.
-- name: FeedEntries :many
SELECT * FROM fs_entries e
WHERE e.storage_key = sqlc.arg(storage_key)::text
  AND e.change_seq > sqlc.arg(after)::bigint AND e.change_seq <= sqlc.arg(upto)::bigint
  AND (sqlc.arg(root_path)::text = '' OR e.path = sqlc.arg(root_path)::text
       OR starts_with(e.path, sqlc.arg(root_path)::text || '/'))
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg(nested)::text[]) AS x(p) WHERE starts_with(e.path, x.p || '/'))
ORDER BY e.change_seq, e.id
LIMIT sqlc.arg(lim);

-- Those of the folders at these paths numbered after upto and with an id
-- after after_id, a folder before what is in it (internal/changes,
-- foldersAhead).
-- name: FeedFoldersAhead :many
SELECT * FROM fs_entries
WHERE storage_key = sqlc.arg(storage_key)::text AND path = ANY(sqlc.arg(paths)::text[])
  AND change_seq > sqlc.arg(upto)::bigint AND id > sqlc.arg(after_id)::bigint
ORDER BY path COLLATE "C";

-- Markers of one storage with numbers in (after, upto], oldest first; the
-- reader keeps those that concern the mount (internal/changes).
-- The policy items of one storage numbered in (after, upto], oldest first
-- (the home mount's feed only, docs/sync-api.md 6.3).
-- name: FeedPolicy :many
SELECT seq, e2ee FROM fs_policy_events
WHERE storage_key = sqlc.arg(storage_key)::text AND seq > sqlc.arg(after)::bigint AND seq <= sqlc.arg(upto)::bigint
ORDER BY seq
LIMIT sqlc.arg(lim);

-- One policy item for each person's home storage, each taking that
-- storage's next number, in one statement. The heads are locked in the
-- order the people are given (internal/orgpolicy sorts them by storage
-- key, the one order every writer takes heads in: internal/files feed.go).
-- name: AddPolicyEvents :exec
WITH want AS (
    SELECT 'home:' || (sqlc.arg(user_ids)::bigint[])[i] AS storage_key, (sqlc.arg(modes)::text[])[i] AS e2ee, i AS ord
    FROM generate_subscripts(sqlc.arg(user_ids)::bigint[], 1) AS i
), num AS (
    INSERT INTO fs_feed_heads AS h (storage_key, seq)
    SELECT storage_key, 1 FROM want ORDER BY ord
    ON CONFLICT (storage_key) DO UPDATE SET seq = h.seq + 1
    RETURNING h.storage_key, h.seq
)
INSERT INTO fs_policy_events (storage_key, seq, e2ee)
SELECT num.storage_key, num.seq, want.e2ee FROM num JOIN want USING (storage_key);

-- name: FeedGone :many
SELECT * FROM fs_gone
WHERE storage_key = sqlc.arg(storage_key)::text AND seq > sqlc.arg(after)::bigint AND seq <= sqlc.arg(upto)::bigint
ORDER BY seq, entry_id
LIMIT sqlc.arg(lim);

-- A listing's page: the entries at or below root_path (less the other
-- mounts' subtrees inside it) after an id, in id order, which no rename or
-- move during the listing can disturb.
-- name: TreeEntries :many
SELECT * FROM fs_entries e
WHERE e.storage_key = sqlc.arg(storage_key)::text AND e.id > sqlc.arg(after_id)::bigint
  AND (sqlc.arg(root_path)::text = '' OR e.path = sqlc.arg(root_path)::text
       OR starts_with(e.path, sqlc.arg(root_path)::text || '/'))
  AND NOT EXISTS (SELECT 1 FROM unnest(sqlc.arg(nested)::text[]) AS x(p) WHERE starts_with(e.path, x.p || '/'))
ORDER BY e.id
LIMIT sqlc.arg(lim);

-- The encryption of the folders among these entries that are the top of
-- an encrypted folder, with an end-to-end folder's metadata counter.
-- name: CryptOfEntries :many
SELECT c.entry_id, c.mode, coalesce(m.counter, 0)::bigint AS counter
FROM crypt_folders c LEFT JOIN crypt_metadata m ON m.entry_id = c.entry_id
WHERE c.entry_id = ANY(sqlc.arg(ids)::bigint[]);

-- `hearth sync new-epoch` and the restore guard: every storage gets a new
-- random epoch, so every cursor handed out before is answered "expired,
-- epoch".
-- name: NewEpochs :execrows
UPDATE fs_feed_heads SET epoch = fs_new_epoch();

-- With new epochs, every sequence that entry ids, mount ids (shares, spaces'
-- libraries, external storages, remote shares) and
-- device ids are made from moves on by 2^32, so that no id the lineage a
-- restore lost had given out is given again (docs/sync-api.md 1.4, 6.8;
-- ruling R22). nextval first: the sequence's own next value is the floor
-- even when no row holds it (a rolled-back insert took it).
-- name: MoveIDSequences :exec
SELECT setval(s, nextval(s) + 4294967296)
FROM unnest(ARRAY[
    pg_get_serial_sequence('fs_entries', 'id'),
    pg_get_serial_sequence('shares', 'id'),
    pg_get_serial_sequence('space_libraries', 'id'),
    pg_get_serial_sequence('external_mounts', 'id'),
    pg_get_serial_sequence('remote_shares', 'id'),
    pg_get_serial_sequence('sync_devices', 'id'),
    -- Other servers know chats, their files and calls by these numbers.
    pg_get_serial_sequence('talk_rooms', 'id'),
    pg_get_serial_sequence('talk_attachments', 'id'),
    pg_get_serial_sequence('talk_calls', 'id'),
    -- A device asks for the chat keys after the last number it has.
    'talk_change_seq'
]::text[]) AS s;

-- The same for what chats numbered here gave out: message numbers, and a
-- group's changes to other servers. A phone, an open page or a server that
-- has some of the lost ones would pass new ones under the same numbers
-- over, without a word.
-- name: MoveTalkNumbers :exec
UPDATE talk_rooms SET last_seq = last_seq + 1000000, rev = rev + 1000000 WHERE host = '';

-- name: RecordNewEpochs :exec
INSERT INTO sync_new_epochs (reason) VALUES (sqlc.arg(reason));

-- name: LastNewEpochs :one
SELECT * FROM sync_new_epochs ORDER BY id DESC LIMIT 1;

-- The restore guard's value in the database (lineage.go).
-- name: GetLineage :one
SELECT value FROM sync_lineage;

-- The renewal's write is tied to the value compared: a database put back
-- between the comparison and this write changes nothing here (0 rows),
-- and the guard reads again and finds it.
-- name: RenewLineage :execrows
UPDATE sync_lineage SET value = sqlc.arg(value), renewed = now() WHERE value = sqlc.arg(compared);

-- The first value, in a database that has none.
-- name: FirstLineage :execrows
INSERT INTO sync_lineage (one, value) VALUES (true, sqlc.arg(value)) ON CONFLICT (one) DO NOTHING;

-- name: HasFeedRows :one
SELECT EXISTS (SELECT 1 FROM fs_feed_heads)::boolean;

-- Markers older than a time go, and each storage remembers the highest
-- number dropped (a cursor below it may have missed one), in one statement.
-- Policy items (fs_policy_events) go by the same age and count the same.
-- name: PruneGone :execrows
WITH markers AS (
    DELETE FROM fs_gone WHERE at < sqlc.arg(before)::timestamptz RETURNING storage_key, seq
), policy AS (
    DELETE FROM fs_policy_events WHERE at < sqlc.arg(before)::timestamptz RETURNING storage_key, seq
), dropped AS (
    SELECT storage_key, seq FROM markers UNION ALL SELECT storage_key, seq FROM policy
), top AS (
    SELECT storage_key, max(seq) AS seq FROM dropped GROUP BY storage_key
)
UPDATE fs_feed_heads h SET pruned_seq = greatest(h.pruned_seq, top.seq) FROM top WHERE h.storage_key = top.storage_key;

-- name: GoneCount :one
SELECT count(*)::bigint FROM fs_gone;

-- name: UpsertAck :exec
INSERT INTO sync_acks (device_id, mount, storage_key, epoch, seq) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (device_id, mount) DO UPDATE SET storage_key = EXCLUDED.storage_key,
    epoch = EXCLUDED.epoch, seq = EXCLUDED.seq, at = now();

-- name: AcksOfDevice :many
SELECT * FROM sync_acks WHERE device_id = $1 ORDER BY mount;

-- The acknowledgements of every live device, for dropping markers early
-- (internal/changes Prune).
-- name: AllAcks :many
SELECT a.* FROM sync_acks a ORDER BY a.device_id, a.mount;

-- Markers of one storage at or below a number every device has applied go
-- early, and the storage remembers how far (same rule as PruneGone).
-- name: PruneGoneUpto :one
WITH dropped AS (
    DELETE FROM fs_gone WHERE storage_key = sqlc.arg(storage_key)::text AND seq <= sqlc.arg(upto)::bigint RETURNING seq
), head AS (
    UPDATE fs_feed_heads h SET pruned_seq = greatest(h.pruned_seq, (SELECT max(seq) FROM dropped))
    WHERE h.storage_key = sqlc.arg(storage_key)::text AND EXISTS (SELECT 1 FROM dropped)
    RETURNING 1
)
SELECT count(*)::bigint FROM dropped;

-- name: StoragesWithGone :many
SELECT DISTINCT storage_key FROM fs_gone ORDER BY storage_key;
