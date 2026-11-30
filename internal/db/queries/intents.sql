-- Intents: operations of internal/files between their first step on the
-- primary store and their record (docs/sync-server.md section 4;
-- internal/files/intent is the only caller).

-- name: AddIntent :one
INSERT INTO fs_intents (kind, key_a, path_a, key_b, path_b, body)
VALUES (sqlc.arg(kind)::text, sqlc.arg(key_a)::text, sqlc.arg(path_a)::text, sqlc.narg(key_b)::text, sqlc.narg(path_b)::text, sqlc.arg(body)::jsonb)
RETURNING *;

-- name: DeleteIntent :execrows
DELETE FROM fs_intents WHERE id = $1;

-- name: GetIntent :one
SELECT * FROM fs_intents WHERE id = $1;

-- The intents with a place in one of these storages: the few a hold must
-- look at (the table is empty unless a process died mid-operation or an
-- operation is running right now).
-- name: IntentsOfStorages :many
SELECT * FROM fs_intents
WHERE key_a = ANY(sqlc.arg(keys)::text[]) OR key_b = ANY(sqlc.arg(keys)::text[])
ORDER BY id;

-- name: AllIntents :many
SELECT * FROM fs_intents ORDER BY id;
