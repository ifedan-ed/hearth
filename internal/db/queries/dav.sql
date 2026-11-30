-- name: DavProps :many
SELECT * FROM dav_props WHERE file_id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY file_id, ns, name;

-- name: SetDavProp :exec
INSERT INTO dav_props (file_id, ns, name, xmlns, value) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (file_id, ns, name) DO UPDATE SET xmlns = EXCLUDED.xmlns, value = EXCLUDED.value;

-- name: RemoveDavProp :exec
DELETE FROM dav_props WHERE file_id = $1 AND ns = $2 AND name = $3;

-- name: CopyDavProps :exec
INSERT INTO dav_props (file_id, ns, name, xmlns, value)
SELECT sqlc.arg(to_id)::bigint, ns, name, xmlns, value FROM dav_props WHERE file_id = sqlc.arg(from_id)::bigint
ON CONFLICT DO NOTHING;
