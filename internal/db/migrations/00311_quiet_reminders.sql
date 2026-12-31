-- +goose Up
-- Reminders that went quiet start again. Up to version 1.1.1 a job that
-- asked for itself again while it ran was forgotten, so a repeating event
-- or task reminded once, and a signature request likewise. What was meant
-- to come next is still written down; only its job is missing.
--
-- Nothing old is sent. A calendar reminder whose time went by while it was
-- quiet is given this moment as its time: its job finds no reminder due
-- just then and plans the next one after it (internal/pim/sched fire).
-- A signature request waits a whole interval from now.
--
-- Data only: the previous release runs these jobs as it runs its own.
SET LOCAL lock_timeout = '5s';
UPDATE pim_alarms a SET fire_at = now()
WHERE a.fire_at < now() AND NOT EXISTS (
    SELECT 1 FROM jobs j WHERE j.kind = 'pim.alarm' AND j.key = 'obj:' || a.object_id AND j.state IN ('pending', 'running'));

INSERT INTO jobs (kind, key, payload, run_at)
SELECT 'pim.alarm', 'obj:' || object_id, jsonb_build_object('object', object_id), min(fire_at)
FROM pim_alarms GROUP BY object_id
ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL DO NOTHING;

INSERT INTO jobs (kind, key, payload, run_at)
SELECT 'signing.remind', id::text, jsonb_build_object('request', id), now() + make_interval(days => remind_days)
FROM sign_requests WHERE status = 'active' AND remind_days > 0
ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL DO NOTHING;

-- +goose Down
-- The jobs stay: they are the previous release's own kind of job.
SELECT 1;
