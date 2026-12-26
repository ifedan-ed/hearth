-- name: InsertAudit :exec
INSERT INTO audit_log (actor_id, actor_name, action, target_type, target_id, target_name, ip, user_agent, details)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- Newest first: by keyset (before_id), or a page of the log (off), of the
-- entries with q in who, what, on what or from where.
-- name: ListAudit :many
SELECT * FROM audit_log
WHERE (sqlc.arg(before_id)::bigint = 0 OR id < sqlc.arg(before_id)::bigint)
  AND (sqlc.arg(action_prefix)::text = '' OR action LIKE sqlc.arg(action_prefix)::text || '%')
  AND (sqlc.narg(actor_id)::bigint IS NULL OR actor_id = sqlc.narg(actor_id)::bigint)
  AND (sqlc.arg(words)::text = '' OR position(lower(sqlc.arg(words)::text) IN lower(actor_name || ' ' || replace(action, '_', ' ') || ' ' || target_name || ' ' || ip)) > 0)
ORDER BY id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: CountAudit :one
-- How many entries ListAudit has in all.
SELECT count(*) FROM audit_log
WHERE (sqlc.arg(action_prefix)::text = '' OR action LIKE sqlc.arg(action_prefix)::text || '%')
  AND (sqlc.arg(words)::text = '' OR position(lower(sqlc.arg(words)::text) IN lower(actor_name || ' ' || replace(action, '_', ' ') || ' ' || target_name || ' ' || ip)) > 0);

-- The audit log's hash chain (internal/audit chain.go; migration 00115).

-- name: AuditChainHead :one
-- The last sealed entry's place and hash.
SELECT chain_seq::bigint AS seq, hash FROM audit_log
WHERE chain_seq IS NOT NULL ORDER BY chain_seq DESC LIMIT 1;

-- name: AuditUnsealed :many
-- Entries not sealed yet, oldest id first (the partial index).
SELECT * FROM audit_log WHERE chain_seq IS NULL ORDER BY id LIMIT sqlc.arg(lim);

-- name: AuditSeal :exec
-- Seals a batch in one statement; the trigger lets each through once.
UPDATE audit_log a SET chain_seq = v.seq, prev_hash = v.prev, hash = v.hash
FROM (SELECT unnest(sqlc.arg(ids)::bigint[]) AS id, unnest(sqlc.arg(seqs)::bigint[]) AS seq,
             unnest(sqlc.arg(prevs)::bytea[]) AS prev, unnest(sqlc.arg(hashes)::bytea[]) AS hash) v
WHERE a.id = v.id AND a.chain_seq IS NULL;

-- name: AuditChainPage :many
-- Sealed entries after a place, in chain order: Verify's next page.
SELECT * FROM audit_log WHERE chain_seq > sqlc.arg(after)::bigint ORDER BY chain_seq LIMIT sqlc.arg(lim);

-- name: AuditUnsealedBefore :one
-- How many entries older than a time are still not sealed (the sealer
-- runs every minute: any is a fault).
SELECT count(*) FROM audit_log WHERE chain_seq IS NULL AND at < sqlc.arg(before_at);

-- name: AuditInsertAnchor :exec
INSERT INTO audit_anchors (day, seq, hash) VALUES ($1, $2, $3) ON CONFLICT (day) DO NOTHING;

-- name: AuditLastAnchor :one
SELECT * FROM audit_anchors ORDER BY day DESC LIMIT 1;

-- name: AuditAnchors :many
-- Every anchor, in chain order (a few hundred a year).
SELECT * FROM audit_anchors ORDER BY seq, day;

-- name: AuditPruneBoundary :one
-- The last anchor taken before the prune's cut (its day two days before
-- the cut's: an anchor is taken just after its day ends): the log is
-- pruned to an anchor only, so what is left still starts from its hash.
SELECT coalesce(max(seq), 0)::bigint FROM audit_anchors WHERE day < sqlc.arg(before_day)::date - 1;

-- name: AuditChainLock :exec
-- One seal at a time, until its transaction ends.
SELECT pg_advisory_xact_lock(sqlc.arg(key)::bigint);

-- name: AuditTopAnchor :one
-- The anchor furthest along the chain: where a chain pruned to it goes on.
SELECT * FROM audit_anchors ORDER BY seq DESC LIMIT 1;
