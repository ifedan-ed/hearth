-- The weekly summary for admins (internal/digest) and the figures kept for
-- it (internal/stats). Every count takes the week as [since, until).

-- name: GetDigestSettings :one
SELECT * FROM digest_settings WHERE id;

-- name: EnsureDigestSettings :exec
INSERT INTO digest_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: SetDigestSettings :one
UPDATE digest_settings SET enabled = $1, weekday = $2, hour = $3, time_zone = $4, send_to = $5, addresses = $6,
    updated_at = now()
WHERE id RETURNING *;

-- name: DigestMarkSent :exec
UPDATE digest_settings SET last_sent_for = $1 WHERE id;

-- name: DigestAdminEmails :many
SELECT email::text FROM users WHERE is_admin AND disabled_at IS NULL AND email IS NOT NULL ORDER BY lower(email);

-- name: DigestAdminsWithoutEmail :one
SELECT count(*) FROM users WHERE is_admin AND disabled_at IS NULL AND email IS NULL;

-- ---------------------------------------------------------------- stats --

-- name: StatsAddRoute :exec
INSERT INTO stats_routes (day, route, method, n, total_ms, buckets) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (day, route, method) DO UPDATE SET n = stats_routes.n + excluded.n,
    total_ms = stats_routes.total_ms + excluded.total_ms,
    buckets = ARRAY(SELECT coalesce(stats_routes.buckets[i], 0) + coalesce(excluded.buckets[i], 0)
                    FROM generate_series(1, greatest(cardinality(stats_routes.buckets), cardinality(excluded.buckets))) AS i
                    ORDER BY i);

-- name: StatsAddErrors :exec
INSERT INTO stats_errors (day, msg, n) VALUES ($1, $2, $3)
ON CONFLICT (day, msg) DO UPDATE SET n = stats_errors.n + excluded.n;

-- name: StatsSeen :exec
INSERT INTO stats_instances (worker, release, started_at, seen_at) VALUES ($1, $2, $3, now())
ON CONFLICT (worker) DO UPDATE SET release = excluded.release, started_at = excluded.started_at, seen_at = now();

-- The day's accounts and storage, measured now (written again if the day
-- already has a row: the last measurement of a day stands).
-- name: StatsRecordDay :exec
INSERT INTO stats_daily (day, accounts, storage_bytes)
VALUES (sqlc.arg(day)::date,
        (SELECT count(*) FROM users WHERE disabled_at IS NULL),
        (SELECT coalesce(sum(size), 0) FROM fs_entries WHERE path = ''
           AND (storage_key LIKE 'home:%' OR storage_key LIKE 'tf:%' OR storage_key LIKE 'lib:%'))::bigint)
ON CONFLICT (day) DO UPDATE SET accounts = excluded.accounts, storage_bytes = excluded.storage_bytes;

-- name: StatsPrune :exec
WITH a AS (DELETE FROM stats_routes WHERE stats_routes.day < sqlc.arg(before)::date),
     b AS (DELETE FROM stats_errors WHERE stats_errors.day < sqlc.arg(before)::date),
     c AS (DELETE FROM stats_daily WHERE stats_daily.day < sqlc.arg(before)::date)
DELETE FROM stats_instances WHERE seen_at < sqlc.arg(before)::date;

-- The latest day on or before a date that has a row: last week's figures.
-- name: StatsDayOnOrBefore :one
SELECT * FROM stats_daily WHERE day <= $1 ORDER BY day DESC LIMIT 1;

-- name: StatsInstances :many
SELECT * FROM stats_instances WHERE seen_at >= $1 ORDER BY started_at;

-- A report's days end before the day it is made on, which is the next one's
-- first.
-- name: StatsRoutes :many
SELECT route, method, sum(n)::bigint AS n, sum(total_ms)::float8 AS total_ms,
    ARRAY(SELECT sum(x)::bigint FROM stats_routes r2, unnest(r2.buckets) WITH ORDINALITY AS u(x, i)
          WHERE r2.route = r.route AND r2.method = r.method AND r2.day >= sqlc.arg(since)::date AND r2.day < sqlc.arg(until)::date
          GROUP BY i ORDER BY i)::bigint[] AS buckets
FROM stats_routes r WHERE day >= sqlc.arg(since)::date AND day < sqlc.arg(until)::date
GROUP BY route, method;

-- name: StatsErrors :many
SELECT msg, sum(n)::bigint AS n FROM stats_errors WHERE day >= sqlc.arg(since)::date AND day < sqlc.arg(until)::date
GROUP BY msg ORDER BY n DESC, msg;

-- --------------------------------------------------------------- people --

-- name: DigestAccounts :one
SELECT count(*) FILTER (WHERE disabled_at IS NULL) AS enabled,
       count(*) FILTER (WHERE disabled_at IS NULL AND kind = 'guest') AS guests,
       count(*) FILTER (WHERE disabled_at IS NOT NULL) AS disabled
FROM users WHERE kind <> 'remote';

-- The week's sign-ins and the accounts behind them. People are accounts
-- that still exist; accounts deleted since (a test's temporary ones, an
-- account removed) are counted apart, so "by 75 people" on a server of
-- ten is never said again (2026-12-14: 68 of 75 were deleted). A sign-in
-- held back names what was typed: the accounts it matches (by user name
-- or address, one account however it was typed) are locked out, and the
-- names that match none (an attacker's
-- guesses, a client's old login) are counted apart.
-- name: DigestAudit :one
SELECT count(*) FILTER (WHERE a.action = 'signin.ok') AS signins,
       count(DISTINCT a.actor_id) FILTER (WHERE a.action = 'signin.ok'
           AND EXISTS (SELECT 1 FROM users u WHERE u.id = a.actor_id)) AS people_signed_in,
       count(DISTINCT a.actor_id) FILTER (WHERE a.action = 'signin.ok'
           AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = a.actor_id)) AS deleted_signed_in,
       count(*) FILTER (WHERE a.action IN ('signin.failed', 'signin.second_factor_failed')) AS failed,
       (SELECT count(DISTINCT u.id) FROM audit_log t JOIN users u
            ON lower(u.username) = lower(t.target_name) OR lower(u.email) = lower(t.target_name)
          WHERE t.action = 'signin.throttled' AND t.at >= sqlc.arg(since) AND t.at < sqlc.arg(until)) AS locked_out,
       count(DISTINCT lower(a.target_name)) FILTER (WHERE a.action = 'signin.throttled' AND a.target_name <> ''
           AND NOT EXISTS (SELECT 1 FROM users u WHERE lower(u.username) = lower(a.target_name) OR lower(u.email) = lower(a.target_name))) AS names_locked_out,
       count(*) FILTER (WHERE a.action = 'security.app_password_created') AS app_passwords,
       count(*) FILTER (WHERE a.action = 'security.passkey_added') AS passkeys
FROM audit_log a WHERE a.at >= sqlc.arg(since) AND a.at < sqlc.arg(until);

-- name: DigestDevices :one
SELECT count(*) FROM push_devices WHERE created_at >= sqlc.arg(since) AND created_at < sqlc.arg(until);

-- name: DigestVirusFound :many
SELECT coalesce(details->>'virus', '')::text AS virus, actor_name, count(*) AS n
FROM audit_log WHERE action = 'security.virus_found' AND at >= sqlc.arg(since) AND at < sqlc.arg(until)
GROUP BY 1, 2 ORDER BY n DESC, 1, 2;

-- ---------------------------------------------------------------- files --

-- name: DigestStorage :one
SELECT coalesce(sum(size), 0)::bigint FROM fs_entries WHERE path = ''
    AND (storage_key LIKE 'home:%' OR storage_key LIKE 'tf:%' OR storage_key LIKE 'lib:%');

-- Files added, not folders: a folder's "created" carries {"folder": true}
-- (internal/files), so older entries without the mark are told apart by
-- the entry, while it exists.
-- name: DigestFilesAdded :one
SELECT count(*) FROM activities a
WHERE a.action = 'created' AND a.at >= sqlc.arg(since) AND a.at < sqlc.arg(until)
  AND NOT coalesce((a.details->>'folder')::boolean, false)
  AND NOT EXISTS (SELECT 1 FROM fs_entries e WHERE e.id = a.file_id AND e.is_dir);

-- name: DigestShares :one
SELECT count(*) FILTER (WHERE share_type IN ('user', 'group', 'team')) AS internal,
       count(*) FILTER (WHERE share_type = 'link') AS links,
       count(*) FILTER (WHERE share_type = 'email') AS by_mail,
       count(*) FILTER (WHERE share_type = 'remote') AS federated
FROM shares WHERE created_at >= sqlc.arg(since) AND created_at < sqlc.arg(until);

-- Links (and shares by mail, which are links sent for you) that stop
-- working within the coming week.
-- name: DigestLinksExpiring :one
SELECT count(*) FROM shares WHERE share_type IN ('link', 'email')
    AND expires_at > sqlc.arg(now) AND expires_at <= sqlc.arg(until);

-- What each active member's own files take, for the near-quota check
-- (internal/digest checkQuota, which judges it against internal/quota's
-- effective limit). Empty storages are left out: they are near nothing.
-- name: DigestHomeUse :many
SELECT u.id, u.username, e.size::bigint AS used
FROM users u JOIN fs_entries e ON e.storage_key = 'home:' || u.id AND e.path = ''
WHERE u.disabled_at IS NULL AND u.kind = 'user' AND e.size > 0;

-- Spaces' libraries at or past the share of their quota given.
-- name: DigestNearQuotaFolders :many
SELECT l.id, (s.title || CASE WHEN l.id = (SELECT min(x.id) FROM space_libraries x WHERE x.space_id = s.id) THEN '' ELSE ' - ' || l.title END)::text AS name,
       l.quota_bytes::bigint AS quota, coalesce(e.size, 0)::bigint AS used
FROM space_libraries l JOIN spaces s ON s.id = l.space_id JOIN fs_entries e ON e.storage_key = l.storage_key AND e.path = ''
WHERE l.quota_bytes IS NOT NULL AND l.quota_bytes > 0
  AND e.size >= l.quota_bytes * sqlc.arg(share)::float8
ORDER BY e.size::float8 / l.quota_bytes DESC, name;

-- ------------------------------------------------- spaces, calendar, notes --

-- name: DigestSpaces :one
SELECT (SELECT count(*) FROM spaces s WHERE s.created_at >= sqlc.arg(since) AND s.created_at < sqlc.arg(until)) AS spaces_made,
       count(*) FILTER (WHERE published_at >= sqlc.arg(since) AND published_at < sqlc.arg(until)) AS published,
       count(*) FILTER (WHERE modified_at >= sqlc.arg(since) AND modified_at < sqlc.arg(until)) AS edited
FROM space_pages;

-- Events in calendars (not subscriptions, which are copies refreshed
-- from elsewhere).
-- name: DigestEvents :one
SELECT count(*) FILTER (WHERE o.created_at >= sqlc.arg(since) AND o.created_at < sqlc.arg(until)) AS added,
       count(*) FILTER (WHERE o.created_at < sqlc.arg(since) AND o.modified_at >= sqlc.arg(since) AND o.modified_at < sqlc.arg(until)) AS changed
FROM pim_objects o JOIN pim_collections c ON c.id = o.collection_id
WHERE c.kind = 'calendar' AND o.component = 'VEVENT';

-- name: DigestNotes :one
SELECT count(*) FILTER (WHERE created_at >= sqlc.arg(since) AND created_at < sqlc.arg(until)) AS created,
       count(*) FILTER (WHERE created_at < sqlc.arg(since) AND updated_at >= sqlc.arg(since) AND updated_at < sqlc.arg(until)) AS edited
FROM note_pages;

-- Counts only: never what was asked or answered.
-- name: DigestCopilot :one
SELECT (SELECT count(*) FROM copilot_messages m WHERE m.role = 'user' AND m.created_at >= sqlc.arg(since) AND m.created_at < sqlc.arg(until)) AS questions,
       (SELECT count(DISTINCT c.user_id) FROM copilot_messages m JOIN copilot_chats c ON c.id = m.chat_id
          WHERE m.role = 'user' AND m.created_at >= sqlc.arg(since) AND m.created_at < sqlc.arg(until)) AS people,
       (SELECT count(*) FROM copilot_chats c WHERE c.created_at >= sqlc.arg(since) AND c.created_at < sqlc.arg(until)) AS chats,
       (SELECT count(*) FROM copilot_actions a WHERE a.state = 'done' AND a.decided_at >= sqlc.arg(since) AND a.decided_at < sqlc.arg(until)) AS actions;

-- --------------------------------------------------------------- system --

-- Jobs that failed for good in the week, except recurring ones (their
-- latest run decides; see DigestRecurringFailing), by kind.
-- name: DigestFailedJobs :many
SELECT kind, count(*) AS n, (array_agg(last_error ORDER BY finished_at DESC))[1]::text AS last_error
FROM jobs WHERE state = 'failed' AND finished_at >= sqlc.arg(since) AND finished_at < sqlc.arg(until)
  AND key IS DISTINCT FROM 'recurring'
GROUP BY kind ORDER BY kind;

-- Recurring kinds whose latest finished run failed: still failing now.
-- name: DigestRecurringFailing :many
SELECT kind, last_error, finished_at::timestamptz AS finished_at FROM (
    SELECT DISTINCT ON (kind) kind, state, last_error, finished_at FROM jobs
    WHERE key = 'recurring' AND state IN ('done', 'failed') AND finished_at IS NOT NULL
    ORDER BY kind, finished_at DESC) latest
WHERE state = 'failed' ORDER BY kind;

-- Jobs waiting for another attempt after failing several times.
-- name: DigestRetryingJobs :many
SELECT kind, count(*) AS n, max(attempts)::int AS attempts, (array_agg(last_error ORDER BY id DESC))[1]::text AS last_error
FROM jobs WHERE state = 'pending' AND attempts >= sqlc.arg(min_attempts)::int AND last_error <> ''
GROUP BY kind ORDER BY kind;

-- name: DigestDatabaseSize :one
SELECT pg_database_size(current_database())::bigint;
