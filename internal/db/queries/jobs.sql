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

-- A newer timed message replaces only one still waiting. A worker
-- already holds a running job's payload and finishes it by id.
-- name: EnqueueWaitingJob :one
INSERT INTO jobs (kind, key, payload, run_at, max_attempts) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL
DO UPDATE SET payload = EXCLUDED.payload, run_at = EXCLUDED.run_at, max_attempts = EXCLUDED.max_attempts
WHERE jobs.state = 'pending'
RETURNING id;

-- Only after EnqueueWaitingJob locked the running job in this transaction.
-- name: ClearRunningJobKey :exec
UPDATE jobs SET key = NULL WHERE kind = $1 AND key = $2 AND state = 'running';

-- Many keyed jobs of one kind in one statement (a rescan's backlog),
-- each as EnqueueJob would, but a backlog's (priority 0 and under) leaves
-- a job waiting to be tried again its time: a sweep repeated every few
-- minutes would use up its tries.
-- name: EnqueueJobs :execrows
INSERT INTO jobs (kind, key, payload, run_at, max_attempts, lane, priority)
SELECT sqlc.arg(kind)::text, k.key, p.payload, now(), sqlc.arg(max_attempts)::int, sqlc.arg(lane)::text, sqlc.arg(priority)::int
FROM unnest(sqlc.arg(keys)::text[]) WITH ORDINALITY AS k(key, n)
JOIN unnest(sqlc.arg(payloads)::jsonb[]) WITH ORDINALITY AS p(payload, n) USING (n)
ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL
DO UPDATE SET payload = EXCLUDED.payload, priority = greatest(jobs.priority, EXCLUDED.priority),
    run_at = CASE WHEN EXCLUDED.priority > 0 THEN least(jobs.run_at, EXCLUDED.run_at) ELSE jobs.run_at END;

-- Claim the due jobs (and ones whose instance died mid-run), each by one
-- instance only.
--
-- The due ones and the dead instance's are two locked reads (CTEs: a
-- lock is not allowed in a UNION's branch), each through its
-- state's partial index (jobs_due, jobs_running) and each stopping at lim
-- rows; the nearest lim of both are claimed. One WHERE with "pending OR
-- running" fitted neither index: every claim read the whole table and
-- sorted what was waiting, so a claim's time grew with the backlog (12 ms
-- at 31,000 waiting; docs/performance.md, "Many people at once").
-- name: ClaimJobs :many
WITH due AS (
    SELECT j.id, j.run_at FROM jobs j
    WHERE j.lane = '' AND j.state = 'pending' AND j.run_at <= now()
    ORDER BY j.run_at LIMIT sqlc.arg(lim) FOR UPDATE SKIP LOCKED
), dead AS (
    SELECT j.id, j.run_at FROM jobs j
    WHERE j.lane = '' AND j.state = 'running' AND j.locked_until < now()
    ORDER BY j.locked_until LIMIT sqlc.arg(lim) FOR UPDATE SKIP LOCKED
)
UPDATE jobs SET state = 'running', locked_by = sqlc.arg(worker)::text, attempts = attempts + 1,
       locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id IN (
    SELECT c.id FROM (SELECT * FROM due UNION ALL SELECT * FROM dead) c
    ORDER BY c.run_at
    LIMIT sqlc.arg(lim))
RETURNING *;

-- A finished job of a kind that keeps no history (a photo's stage: its
-- record is the stage row) goes at once, so a backlog of a hundred
-- thousand leaves no rows behind.
-- name: DropFinishedJob :execrows
DELETE FROM jobs WHERE id = $1 AND locked_by = $2 AND run_at = $3;

-- A running job's lease kept alive by its instance (a heartbeat), so a
-- dead instance's job is taken over within one lease, however long the
-- job itself may run.
-- name: ExtendJob :execrows
UPDATE jobs SET locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id = sqlc.arg(id) AND locked_by = sqlc.arg(locked_by) AND state = 'running';

-- A job an instance stopped on shutdown: due again at once, the attempt
-- not counted (it did not fail). One enqueued again meanwhile has another
-- time: no row, and ReopenJob has it wait for that.
-- name: ReleaseJob :execrows
UPDATE jobs SET state = 'pending', run_at = now(), attempts = greatest(attempts - 1, 0), locked_by = '', locked_until = NULL
WHERE id = $1 AND locked_by = $2 AND run_at = $3 AND state = 'running';

-- A laned job that gave its place back (jobs.Yield): due again at once,
-- so behind every job of its priority already waiting, at the priority it
-- names, the attempt not counted.
-- name: YieldJob :exec
UPDATE jobs SET state = 'pending', run_at = now(), attempts = greatest(attempts - 1, 0), priority = sqlc.arg(priority)::int,
       locked_by = '', locked_until = NULL
WHERE id = sqlc.arg(id) AND locked_by = sqlc.arg(locked_by)::text AND state = 'running';

-- How a run ended is written only while the row's time is the one the run
-- was claimed at (run_at, as claimed). A job enqueued again under its key
-- while it runs has a new time and payload: no row is ended then, and
-- ReopenJob has it wait for that time.
-- name: FinishJob :execrows
UPDATE jobs SET state = 'done', finished_at = now(), last_error = '', locked_until = NULL
WHERE id = $1 AND locked_by = $2 AND run_at = $3;

-- name: RetryJob :execrows
UPDATE jobs SET state = 'pending', run_at = sqlc.arg(next)::timestamptz, last_error = sqlc.arg(last_error), locked_until = NULL
WHERE id = $1 AND locked_by = $2 AND run_at = $3;

-- name: FailJob :execrows
UPDATE jobs SET state = 'failed', finished_at = now(), last_error = $4, locked_until = NULL
WHERE id = $1 AND locked_by = $2 AND run_at = $3;

-- A job enqueued again while it ran: waiting for the time it was then
-- given, as a new one.
-- name: ReopenJob :execrows
UPDATE jobs SET state = 'pending', attempts = 0, last_error = '', locked_by = '', locked_until = NULL
WHERE id = $1 AND locked_by = $2 AND state = 'running';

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
  AND (sqlc.arg(words)::text = '' OR position(lower(sqlc.arg(words)::text) IN lower(kind || ' ' || coalesce(key, '') || ' ' || last_error)) > 0)
ORDER BY CASE WHEN state IN ('pending', 'running') THEN run_at END ASC NULLS LAST, finished_at DESC NULLS LAST, id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: CountJobs :one
-- How many jobs ListJobs has in all.
SELECT count(*) FROM jobs WHERE (sqlc.arg(state)::text = '' OR state = sqlc.arg(state)::text) AND (lane = '' OR state <> 'pending')
  AND (sqlc.arg(words)::text = '' OR position(lower(sqlc.arg(words)::text) IN lower(kind || ' ' || coalesce(key, '') || ' ' || last_error)) > 0);

-- name: RequeueJob :execrows
UPDATE jobs SET state = 'pending', run_at = now(), attempts = 0, last_error = '' WHERE id = $1 AND state = 'failed';

-- A failed job asked for again whose key another waiting job holds (a
-- recurring one's next run): that one runs now.
-- name: RunWaitingTwinNow :exec
UPDATE jobs w SET run_at = now() FROM jobs f
WHERE f.id = $1 AND w.kind = f.kind AND w.key = f.key AND w.state = 'pending';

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
--
-- "The lane is not the empty one" in this and the next two statements
-- says what is always true of a lane's name, for the planner: the lanes'
-- index (jobs_lane_due) holds only rows with a lane, and with the lane a
-- parameter Postgres can prove the index fits only when the statement
-- says so. Without it the statement could never keep a prepared plan and
-- was planned again at every call, up to two thirds of the call's time
-- (docs/performance.md, "The database, second pass").
--
-- As ClaimJobs: waiting and abandoned jobs are two branches, the waiting
-- ones read in jobs_lane_due's own order (priority, then age) and stopped
-- at lim, so a claim costs the same with ten jobs waiting or a quarter of
-- a million (an index backlog after a big upload or a move).
-- name: ClaimLaneJobs :many
WITH due AS (
    SELECT j.id, j.priority, j.run_at FROM jobs j
    WHERE j.lane = sqlc.arg(lane)::text AND j.lane <> '' AND j.state = 'pending'
      AND j.priority >= sqlc.arg(min_priority)::int AND j.run_at <= now()
    ORDER BY j.priority DESC, j.run_at, j.id LIMIT sqlc.arg(lim) FOR UPDATE SKIP LOCKED
), dead AS (
    SELECT j.id, j.priority, j.run_at FROM jobs j
    WHERE j.lane = sqlc.arg(lane)::text AND j.lane <> '' AND j.state = 'running'
      AND j.priority >= sqlc.arg(min_priority)::int AND j.locked_until < now()
    ORDER BY j.locked_until LIMIT sqlc.arg(lim) FOR UPDATE SKIP LOCKED
)
UPDATE jobs SET state = 'running', locked_by = sqlc.arg(worker)::text, attempts = attempts + 1,
       locked_until = now() + make_interval(secs => sqlc.arg(lease_seconds)::int)
WHERE id IN (
    SELECT c.id FROM (SELECT * FROM due UNION ALL SELECT * FROM dead) c
    ORDER BY c.priority DESC, c.run_at, c.id
    LIMIT sqlc.arg(lim))
RETURNING *;

-- The bulk jobs a lane started this minute (0 in a new minute).
-- name: LaneRateUsed :one
SELECT coalesce((SELECT used FROM job_lane_rates WHERE lane = $1 AND minute = date_trunc('minute', now())), 0)::int;

-- name: AddLaneRateUsed :exec
INSERT INTO job_lane_rates (lane, minute, used) VALUES ($1, date_trunc('minute', now()), $2)
ON CONFLICT (lane) DO UPDATE SET used = CASE WHEN job_lane_rates.minute = EXCLUDED.minute THEN job_lane_rates.used + EXCLUDED.used ELSE EXCLUDED.used END,
    minute = EXCLUDED.minute;

-- Whether a lane has backlog due now (a job below the priority): the
-- claim's question, answered at the first such row instead of counting
-- every waiting job on every claim.
-- It reads the lowest priority due, from the low end of jobs_lane_due
-- (one row); "EXISTS (... priority < below)" let the planner read the
-- table itself whenever the backlog was most of it.
-- A worker may have died after taking the very last job. Check expired
-- leases separately through jobs_running, even with no pending rows.
-- name: LaneBacklogDue :one
SELECT (coalesce((SELECT priority FROM jobs WHERE lane = sqlc.arg(lane)::text AND lane <> '' AND state = 'pending'
    AND run_at <= now() ORDER BY priority, run_at DESC, id DESC LIMIT 1) < sqlc.arg(below)::int, false)
    OR EXISTS (SELECT 1 FROM jobs WHERE lane = sqlc.arg(lane)::text AND lane <> '' AND state = 'running'
        AND locked_until < now() AND priority < sqlc.arg(below)::int))::bool;

-- What a lane has waiting, due now: at or above a priority, and in all.
-- name: LaneDue :one
SELECT count(*) FILTER (WHERE priority >= sqlc.arg(min_priority)::int)::bigint AS urgent, count(*)::bigint AS total
FROM jobs WHERE lane = sqlc.arg(lane)::text AND lane <> '' AND state = 'pending' AND run_at <= now();

-- A lease expiring sends no NOTIFY. Wake for it as well as a waiting
-- job. While bulk work is held, only urgent work may wake us sooner
-- than the load or rate recheck.
-- name: LaneNextDue :one
SELECT coalesce(least(
    (SELECT min(run_at) FROM jobs WHERE lane = sqlc.arg(lane)::text AND lane <> '' AND state = 'pending'
        AND priority >= sqlc.arg(min_priority)::int),
    (SELECT min(locked_until) FROM jobs WHERE lane = sqlc.arg(lane)::text AND lane <> '' AND state = 'running'
        AND priority >= sqlc.arg(min_priority)::int)), now() + interval '1 hour')::timestamptz;

-- Admin, Jobs, and the metrics: each lane's jobs by state. One branch per
-- state, each through that state's partial index (jobs_lane_due,
-- jobs_running, jobs_failed), so the finished jobs, which are nearly all
-- of the table, are never read; the three states in one WHERE fitted no
-- index and read every row.
-- name: LaneCounts :many
SELECT lane, 'pending'::text AS state, count(*)::bigint AS n FROM jobs WHERE state = 'pending' AND lane <> '' GROUP BY lane
UNION ALL
SELECT lane, 'running'::text, count(*)::bigint FROM jobs WHERE state = 'running' AND lane <> '' GROUP BY lane
UNION ALL
SELECT lane, 'failed'::text, count(*)::bigint FROM jobs WHERE state = 'failed' AND lane <> '' GROUP BY lane;

-- Waiting jobs of kinds whose keys start with a prefix (a mail account's
-- snoozes and scheduled sends).
-- name: WaitingJobsByKeyPrefix :many
SELECT * FROM jobs WHERE state = 'pending' AND key LIKE sqlc.arg(prefix)::text || '%' AND kind = ANY(sqlc.arg(kinds)::text[])
ORDER BY run_at;

-- name: DeleteWaitingJobByKey :execrows
DELETE FROM jobs WHERE kind = $1 AND key = $2 AND state = 'pending';

-- Takes a waiting job back and answers what it carried: a lookup by its
-- exact kind and key (the unique index's), never a scan.
-- name: TakeWaitingJob :one
DELETE FROM jobs WHERE kind = $1 AND key = $2 AND state = 'pending' RETURNING payload;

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
-- The timed jobs and the lanes are asked apart, each through its own
-- partial index (jobs_due, jobs_lane_due): one WHERE over both fitted
-- neither and read the whole table.
-- name: LaneBacklog :many
SELECT ''::text AS lane, count(*)::bigint AS due, coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8 AS oldest_seconds
FROM jobs WHERE state = 'pending' AND lane = '' AND run_at <= now() HAVING count(*) > 0
UNION ALL
SELECT lane, count(*)::bigint, coalesce(extract(epoch FROM now() - min(run_at)), 0)::float8
FROM jobs WHERE state = 'pending' AND lane <> '' AND run_at <= now() GROUP BY lane;
