-- Storage quotas (internal/quota; migration 00201). These read what the
-- rule needs; the rule itself (own, then the largest group, then the
-- default) is internal/quota.Resolve's, never written here.

-- What decides each person's quota: their own (NULL: none of their own;
-- -1: their own "No limit"), every quota of a group they are in, by
-- name, and the default. One row per person asked for, in one statement
-- whatever their number (group_members_user, the users key).
-- name: QuotaInputs :many
SELECT u.id,
       u.quota_bytes AS own,
       coalesce(array_agg(g.quota_bytes ORDER BY g.id) FILTER (WHERE g.quota_bytes IS NOT NULL), '{}')::bigint[] AS group_quotas,
       coalesce(array_agg(g.name ORDER BY g.id) FILTER (WHERE g.quota_bytes IS NOT NULL), '{}')::text[] AS group_names,
       (SELECT s.default_quota_bytes FROM storage_settings s WHERE s.id) AS default_quota
FROM users u
LEFT JOIN group_members m ON m.user_id = u.id
LEFT JOIN groups g ON g.id = m.group_id
WHERE u.id = ANY(sqlc.arg(ids)::bigint[])
GROUP BY u.id;

-- The default quota; no row (an emptied test database) reads as none.
-- name: DefaultQuota :many
SELECT default_quota_bytes FROM storage_settings WHERE id;

-- name: SetDefaultQuota :exec
INSERT INTO storage_settings (default_quota_bytes) VALUES ($1)
ON CONFLICT (id) DO UPDATE SET default_quota_bytes = EXCLUDED.default_quota_bytes, updated_at = now();

-- name: SetGroupQuota :one
UPDATE groups SET quota_bytes = $2 WHERE id = $1 RETURNING name;
