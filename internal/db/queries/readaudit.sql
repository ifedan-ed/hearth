-- name: AuditReadsOn :one
-- Whether any policy audits reads (internal/readaudit keeps reads in
-- memory only then).
SELECT EXISTS (SELECT 1 FROM security_policies WHERE audit_reads)::boolean;

-- name: AddReads :exec
-- A batch of reads, kept only for the people a policy with audit_reads
-- covers, or of everyone (members only, never guests); a file's name is
-- the one it has now, else the one the reader saw.
INSERT INTO audit_reads (at, user_id, username, kind, target, target_name, action, ip)
SELECT r.at, u.id, u.username, r.kind, r.target,
    CASE WHEN r.kind = 'file' THEN coalesce((SELECT e.name FROM fs_entries e WHERE e.id = r.target::bigint), r.name) ELSE r.name END,
    r.action, r.ip
FROM (SELECT (sqlc.arg(ats)::timestamptz[])[i] AS at, (sqlc.arg(users)::bigint[])[i] AS uid, (sqlc.arg(kinds)::text[])[i] AS kind,
        (sqlc.arg(targets)::text[])[i] AS target, (sqlc.arg(names)::text[])[i] AS name, (sqlc.arg(actions)::text[])[i] AS action,
        (sqlc.arg(ips)::text[])[i] AS ip
      FROM generate_series(1, cardinality(sqlc.arg(users)::bigint[])) AS i) r
JOIN users u ON u.id = r.uid AND u.kind <> 'guest'
WHERE sqlc.arg(everyone)::boolean OR EXISTS (SELECT 1 FROM security_policies p WHERE p.audit_reads
    AND (p.group_id IS NULL OR EXISTS (SELECT 1 FROM group_members m WHERE m.group_id = p.group_id AND m.user_id = u.id)));

-- name: ListReads :many
-- Reads, newest first, before an id (0: from the newest), optionally of
-- one person (by username) and one kind; or a page of them (off), of
-- those with q in who, what or from where.
SELECT * FROM audit_reads
WHERE (sqlc.arg(before)::bigint = 0 OR id < sqlc.arg(before)::bigint)
  AND (sqlc.arg(username)::text = '' OR username = sqlc.arg(username)::text)
  AND (sqlc.arg(kind)::text = '' OR kind = sqlc.arg(kind)::text)
  AND (sqlc.arg(words)::text = '' OR position(lower(sqlc.arg(words)::text) IN lower(username || ' ' || target_name || ' ' || ip)) > 0)
ORDER BY id DESC LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: CountReads :one
-- How many reads ListReads has in all.
SELECT count(*) FROM audit_reads
WHERE (sqlc.arg(username)::text = '' OR username = sqlc.arg(username)::text)
  AND (sqlc.arg(kind)::text = '' OR kind = sqlc.arg(kind)::text)
  AND (sqlc.arg(words)::text = '' OR position(lower(sqlc.arg(words)::text) IN lower(username || ' ' || target_name || ' ' || ip)) > 0);

-- name: ReadsBetween :many
-- Reads in [from, to), oldest first, after an id: an export's next page.
SELECT * FROM audit_reads
WHERE at >= sqlc.arg(from_at) AND at < sqlc.arg(to_at) AND id > sqlc.arg(after)::bigint
ORDER BY id LIMIT sqlc.arg(lim);

-- name: LogBetween :many
-- The audit log in [from, to), oldest first, after an id: an export's
-- next page.
SELECT * FROM audit_log
WHERE at >= sqlc.arg(from_at) AND at < sqlc.arg(to_at) AND id > sqlc.arg(after)::bigint
ORDER BY id LIMIT sqlc.arg(lim);

-- name: AuditKeepDays :one
-- How long audit entries are kept (no row: always).
SELECT coalesce((SELECT keep_days FROM audit_settings), 0)::int;

-- name: SetAuditKeepDays :exec
INSERT INTO audit_settings (id, keep_days) VALUES (true, $1)
ON CONFLICT (id) DO UPDATE SET keep_days = excluded.keep_days;

-- name: PruneReads :execrows
DELETE FROM audit_reads WHERE at < sqlc.arg(before_at);

-- name: AllowLogPrune :exec
-- Lets this transaction delete sealed entries (the trigger of migration
-- 00115 refuses every other deletion).
SELECT set_config('hearth.audit_prune', 'on', true);

-- name: PruneLog :execrows
-- Deletes the log up to an anchor's place (AuditPruneBoundary), never in
-- the middle of the chain.
DELETE FROM audit_log WHERE chain_seq <= sqlc.arg(upto)::bigint;
