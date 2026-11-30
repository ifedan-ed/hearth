-- Every importer's ledger (internal/importkit, migrations 30 and 48).

-- name: ImportItems :many
SELECT kind, source_id, source_tag, target, target_tag FROM import_items
WHERE importer = $1 AND user_id = $2 AND source = $3 AND kind = $4;

-- name: ImportPut :exec
INSERT INTO import_items (importer, user_id, source, kind, source_id, source_tag, target, target_tag)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (user_id, importer, source, kind, source_id) DO UPDATE SET source_tag = excluded.source_tag,
    target = excluded.target, target_tag = excluded.target_tag, copied_at = now();
