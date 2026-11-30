-- Jobs: what each worker reads between claims (NextDue, a lane's due
-- count, the claim's selection), read-only here.
SELECT coalesce(least(
    (SELECT min(run_at) FROM jobs WHERE state = 'pending' AND lane = ''),
    (SELECT min(locked_until) FROM jobs WHERE state = 'running' AND lane = '')), now() + interval '1 hour')::timestamptz;
SELECT count(*) FILTER (WHERE priority >= 1)::bigint AS urgent, count(*)::bigint AS total
FROM jobs WHERE lane = 'photos-thumb' AND state = 'pending' AND run_at <= now();
SELECT count(*)::int FROM jobs WHERE lane = 'photos-thumb' AND state = 'running' AND locked_until >= now();
SELECT id FROM jobs WHERE lane = '' AND ((state = 'pending' AND run_at <= now()) OR (state = 'running' AND locked_until < now()))
ORDER BY run_at LIMIT 8;
