-- Devices of Hearth's own sync engine (internal/auth, syncdevices.go;
-- docs/sync-api.md section 3).

-- The instance's id; made here if the row is missing (the migration makes
-- it; a database emptied by hand, or by the tests, would not have it).
-- name: InstanceID :one
WITH made AS (
    INSERT INTO hearth_instance DEFAULT VALUES ON CONFLICT (one) DO NOTHING RETURNING id
)
SELECT id::text FROM made UNION ALL SELECT id::text FROM hearth_instance LIMIT 1;

-- name: CreateSyncDevice :one
INSERT INTO sync_devices (user_id, name, platform, client, auth, app_password_id, session_id)
VALUES ($1, $2, $3, $4, $5, sqlc.narg(app_password_id)::bigint, sqlc.narg(session_id)::text)
RETURNING *;

-- name: GetSyncDevice :one
SELECT * FROM sync_devices WHERE id = $1;

-- name: ListSyncDevices :many
SELECT * FROM sync_devices WHERE user_id = $1 ORDER BY created_at DESC, id DESC;

-- Every device of the people who have any, for the feed's early marker
-- drop.
-- name: AllSyncDevices :many
SELECT d.id, d.user_id, u.username, u.kind FROM sync_devices d JOIN users u ON u.id = d.user_id ORDER BY d.user_id, d.id;

-- name: RenameSyncDevice :one
UPDATE sync_devices SET name = $2 WHERE id = $1 RETURNING *;

-- name: DeleteSyncDevice :one
DELETE FROM sync_devices WHERE id = $1 AND user_id = $2 RETURNING name;

-- name: DeleteSyncDevicesOfUser :execrows
DELETE FROM sync_devices WHERE user_id = $1;

-- A device was used: when, and from where. At most once a minute per
-- device, so a busy client does not write on every request.
-- name: TouchSyncDevice :exec
UPDATE sync_devices SET last_seen_at = now(), last_address = $2
WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < now() - interval '1 minute' OR last_address <> $2);

-- The device sent X-Hearth-Epoch with a write: from now on every write of
-- its must (docs/sync-api.md 8.1, feature epoch-writes).
-- name: MarkSyncDeviceEpochWrites :exec
UPDATE sync_devices SET epoch_writes = true WHERE id = $1 AND NOT epoch_writes;

-- Devices unused for the idle limit, and devices whose token was never
-- collected a day after they were made.
-- name: DeleteStaleSyncDevices :execrows
DELETE FROM sync_devices
WHERE (last_seen_at IS NULL AND created_at < now() - interval '1 day')
   OR (sqlc.arg(idle_days)::int > 0 AND coalesce(last_seen_at, created_at) < now() - make_interval(days => sqlc.arg(idle_days)::int));

-- name: AddSyncToken :exec
INSERT INTO sync_device_tokens (token_hash, device_id, state) VALUES ($1, $2, $3);

-- A token and its device, with the account: the one lookup of every
-- request a sync token signs.
-- name: FindSyncToken :one
SELECT t.state, t.device_id, d.user_id, d.last_seen_at, d.created_at, d.name, t.retired_at
FROM sync_device_tokens t JOIN sync_devices d ON d.id = t.device_id
WHERE t.token_hash = $1;

-- The rotated token's first use: the current one becomes old, then the
-- next one current (two statements, in one transaction: the index allows
-- one current at a time and is checked row by row).
-- name: RetireCurrentSyncToken :exec
UPDATE sync_device_tokens SET state = 'old', retired_at = sqlc.arg(at)::timestamptz WHERE device_id = sqlc.arg(device_id) AND state = 'current';

-- name: PromoteNextSyncToken :execrows
UPDATE sync_device_tokens SET state = 'current' WHERE device_id = $1 AND token_hash = $2 AND state = 'next';

-- A rotation before the last one's token was used replaces that token.
-- name: DropNextSyncToken :exec
DELETE FROM sync_device_tokens WHERE device_id = $1 AND state = 'next';
