-- BigBlueButtonClaimCleanup. Repeat without consuming the queue.
BEGIN;
WITH due AS (
    SELECT p.room_id FROM bigbluebutton_cleanup p
    WHERE p.connection_id = repeat('a', 64) AND p.due_at IS NOT NULL AND p.due_at <= now()
    ORDER BY p.due_at, p.room_id LIMIT 8 FOR UPDATE SKIP LOCKED
)
UPDATE bigbluebutton_cleanup c SET closing = true, generation = c.generation + 1,
    due_at = now() + interval '2 minutes'
FROM due d WHERE c.room_id = d.room_id
RETURNING c.room_id, c.generation, c.session_id, c.create_time;
ROLLBACK;
