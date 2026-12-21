-- ConferenceClaim after conference_occurrences.sql on a fresh scale database.
BEGIN;
WITH expired AS (
    SELECT p.meeting_id FROM conference_occurrences p
    WHERE p.completed_at IS NOT NULL AND p.completed_at < now() - interval '30 days'
    ORDER BY p.completed_at LIMIT 100 FOR UPDATE SKIP LOCKED
), gone AS (
    DELETE FROM conference_occurrences x USING expired e WHERE x.meeting_id = e.meeting_id
), due AS (
    SELECT p.meeting_id, (p.state = 'running' AND p.remote_id = ''
           AND (p.provider <> 'teams' OR p.retired)) AS park
    FROM conference_occurrences p
    WHERE p.due_at IS NOT NULL AND p.due_at <= now()
    ORDER BY p.due_at, p.meeting_id LIMIT 4 FOR UPDATE SKIP LOCKED
)
UPDATE conference_occurrences o
SET generation = o.generation + 1, attempts = o.attempts + 1,
    state = CASE WHEN d.park THEN 'uncertain' ELSE 'running' END,
    due_at = CASE WHEN NOT d.park THEN now() + interval '90 seconds' END,
    completed_at = CASE WHEN d.park AND o.retired THEN now() END
FROM due d WHERE o.meeting_id = d.meeting_id
RETURNING o.*;
ROLLBACK;
