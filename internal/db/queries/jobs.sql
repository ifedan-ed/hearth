-- Enqueue, or move the waiting job with the same kind and key.
-- A laned job enqueued again keeps the higher of the two priorities and
-- the earlier time: a photo someone opens raises its stage, a rescan
-- never lowers it.
-- name: EnqueueJob :one
INSERT INTO jobs (kind, key, payload, run_at, max_attempts, lane, priority) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL
DO UPDATE SET payload = EXCLUDED.payload,
    run_at = CASE WHEN jobs.lane = '' THEN EXCLUDED.run_at ELSE least(jobs.run_at, EXCLUDED.run_at) END,
    max_attempts = EXCLUDED.max_attempts, priority = greatest(jobs.priority, EXCLUDED.priority)
RETURNING *;

-- Many keyed jobs of one kind in one statement (a rescan's backlog),
-- each as EnqueueJob would.
-- name: EnqueueJobs :execrows
INSERT INTO jobs (kind, key, payload, run_at, max_attempts, lane, priority)
SELECT sqlc.arg(kind)::text, k.key, p.payload, now(), sqlc.arg(max_attempts)::int, sqlc.arg(lane)::text, sqlc.arg(priority)::int
FROM unnest(sqlc.arg(keys)::text[]) WITH ORDINALITY AS k(key, n)
JOIN unnest(sqlc.arg(payloads)::jsonb[]) WITH ORDINALITY AS p(payload, n) USING (n)
ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL
DO UPDATE SET payload = EXCLUDED.payload, priority = greatest(jobs.priority, EXCLUDED.priority);

-- Claim the due jobs (and ones whose instance died mid-run), each by one
-- instance only.
-- name: ClaimJobs :many
UPDATE jobs SET state = 'running', locked_by = sqlc.arg(worker)::text, attempts = attempts + 1,
       locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id IN (
    SELECT id FROM jobs
    WHERE lane = '' AND ((state = 'pending' AND run_at <= now()) OR (state = 'running' AND locked_until < now()))
    ORDER BY run_at
    LIMIT sqlc.arg(lim)
    FOR UPDATE SKIP LOCKED)
RETURNING *;

-- A finished job of a kind that keeps no history (a photo's stage: its
-- record is the stage row) goes at once, so a backlog of a hundred
-- thousand leaves no rows behind.
-- name: DropFinishedJob :exec
DELETE FROM jobs WHERE id = $1 AND locked_by = $2;

-- A running job's lease kept alive by its instance (a heartbeat), so a
-- dead instance's job is taken over within one lease, however long the
-- job itself may run.
-- name: ExtendJob :execrows
UPDATE jobs SET locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id = sqlc.arg(id) AND locked_by = sqlc.arg(locked_by) AND state = 'running';

-- A job an instance stopped on shutdown: due again at once, the attempt
-- not counted (it did not fail).
-- name: ReleaseJob :exec
UPDATE jobs SET state = 'pending', run_at = now(), attempts = greatest(attempts - 1, 0), locked_by = '', locked_until = NULL
WHERE id = $1 AND locked_by = $2 AND state = 'running';

-- name: FinishJob :exec
UPDATE jobs SET state = 'done', finished_at = now(), last_error = '', locked_until = NULL WHERE id = $1 AND locked_by = $2;

-- name: RetryJob :exec
UPDATE jobs SET state = 'pending', run_at = $3, last_error = $4, locked_until = NULL WHERE id = $1 AND locked_by = $2;

-- name: FailJob :exec
UPDATE jobs SET state = 'failed', finished_at = now(), last_error = $3, locked_until = NULL WHERE id = $1 AND locked_by = $2;

-- When the next job falls due: the first waiting one, or the first lease
-- to run out. Each is the first entry of its partial index (jobs_due,
-- jobs_running); as one min over both states it read the whole table on
-- every worker wake-up (12 ms at 33,000 rows, 0.2 ms this way).
-- name: NextDue :one
SELECT coalesce(least(
    (SELECT min(run_at) FROM jobs WHERE state = 'pending' AND lane = ''),
    (SELECT min(locked_until) FROM jobs WHERE state = 'running' AND lane = '')), now() + interval '1 hour')::timestamptz;

-- Laned jobs waiting are summed per lane (LaneCounts), not listed: a
-- backlog would bury everything else.
-- name: ListJobs :many
SELECT * FROM jobs WHERE (sqlc.arg(state)::text = '' OR state = sqlc.arg(state)::text) AND (lane = '' OR state <> 'pending')
ORDER BY CASE WHEN state IN ('pending', 'running') THEN run_at END ASC NULLS LAST, finished_at DESC NULLS LAST, id DESC
LIMIT sqlc.arg(lim);

-- name: RequeueJob :execrows
UPDATE jobs SET state = 'pending', run_at = now(), attempts = 0, last_error = '' WHERE id = $1 AND state = 'failed';

-- name: DeleteJob :execrows
DELETE FROM jobs WHERE id = $1 AND state <> 'running';

-- name: PurgeFinishedJobs :execrows
DELETE FROM jobs WHERE state IN ('done', 'failed') AND finished_at < $1;

-- name: JobCounts :many
SELECT state, count(*)::bigint AS n FROM jobs WHERE lane = '' OR state <> 'pending' GROUP BY state;

-- ---------------------------------------------------------------- lanes --

-- One lane's claim runs in a transaction holding this lock, so two
-- instances never both see a free place.
-- name: LockLane :exec
SELECT pg_advisory_xact_lock(hashtext('hearth-jobs-lane:' || sqlc.arg(lane)::text));

-- Jobs of a lane running now (a lease run out is a dead instance's: not
-- counted, and taken over by the next claim).
-- name: LaneRunning :one
SELECT count(*)::int FROM jobs WHERE lane = $1 AND state = 'running' AND locked_until >= now();

-- Claim up to lim jobs of a lane at or above min_priority, highest first.
-- name: ClaimLaneJobs :many
UPDATE jobs SET state = 'running', locked_by = sqlc.arg(worker)::text, attempts = attempts + 1,
       locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id IN (
    SELECT id FROM jobs
    WHERE lane = sqlc.arg(lane)::text AND priority >= sqlc.arg(min_priority)::int
      AND ((state = 'pending' AND run_at <= now()) OR (state = 'running' AND locked_until < now()))
    ORDER BY priority DESC, run_at, id
    LIMIT sqlc.arg(lim)
    FOR UPDATE SKIP LOCKED)
RETURNING *;

-- The bulk jobs a lane started this minute (0 in a new minute).
-- name: LaneRateUsed :one
SELECT coalesce((SELECT used FROM job_lane_rates WHERE lane = $1 AND minute = date_trunc('minute', now())), 0)::int;

-- name: AddLaneRateUsed :exec
INSERT INTO job_lane_rates (lane, minute, used) VALUES ($1, date_trunc('minute', now()), $2)
ON CONFLICT (lane) DO UPDATE SET used = CASE WHEN job_lane_rates.minute = EXCLUDED.minute THEN job_lane_rates.used + EXCLUDED.used ELSE EXCLUDED.used END,
    minute = EXCLUDED.minute;

-- What a lane has waiting, due now: at or above a priority, and in all.
-- name: LaneDue :one
SELECT count(*) FILTER (WHERE priority >= sqlc.arg(min_priority)::int)::bigint AS urgent, count(*)::bigint AS total
FROM jobs WHERE lane = sqlc.arg(lane)::text AND state = 'pending' AND run_at <= now();

-- When a lane's next job falls due, if none is due now.
-- name: LaneNextDue :one
SELECT coalesce(min(run_at), now() + interval '1 hour')::timestamptz FROM jobs WHERE lane = $1 AND state = 'pending';

-- Admin, Jobs: each lane's jobs by state.
-- name: LaneCounts :many
SELECT lane, state, count(*)::bigint AS n FROM jobs WHERE lane <> '' AND state IN ('pending', 'running', 'failed') GROUP BY lane, state;

-- Waiting jobs of kinds whose keys start with a prefix (a mail account's
-- snoozes and scheduled sends).
-- name: WaitingJobsByKeyPrefix :many
SELECT * FROM jobs WHERE state = 'pending' AND key LIKE sqlc.arg(prefix)::text || '%' AND kind = ANY(sqlc.arg(kinds)::text[])
ORDER BY run_at;

-- name: DeleteWaitingJobByKey :execrows
DELETE FROM jobs WHERE kind = $1 AND key = $2 AND state = 'pending';

-- name: RunWaitingJobNow :execrows
UPDATE jobs SET run_at = now() WHERE kind = $1 AND key = $2 AND state = 'pending';

-- name: SetLaneHeld :exec
-- Why the lane's backlog is held back ('' when it runs), as of now.
INSERT INTO job_lane_held (lane, held, updated_at) VALUES ($1, $2, now())
ON CONFLICT (lane) DO UPDATE SET held = EXCLUDED.held, updated_at = now();

-- name: LanesHeld :many
-- The lanes held back now: a reason no process renewed within two
-- minutes is one whose process has stopped.
SELECT lane, held FROM job_lane_held WHERE held <> '' AND updated_at > now() - interval '2 minutes';

-- Metrics (internal/jobs, metrics.go): per lane (the empty lane is the timed jobs),
-- the jobs due now and how long the oldest of them has waited past its
-- time. Read at most every 15 s, by the process that runs the jobs.
-- name: LaneBacklog :many
SELECT lane, count(*)::bigint AS due, coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8 AS oldest_seconds
FROM jobs WHERE state = 'pending' AND run_at <= now() GROUP BY lane;
