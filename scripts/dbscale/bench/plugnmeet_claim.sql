-- PlugnmeetClaimCleanup. Repeat the same poll without consuming the
-- queue. Account A has nine due and B has 991 earlier deadlines.
BEGIN;
WITH due AS (
    SELECT p.room_id FROM plugnmeet_cleanup p
    WHERE p.connection_id = repeat('a',64) AND p.due_at IS NOT NULL AND p.due_at <= now()
    ORDER BY p.due_at, p.room_id LIMIT 8 FOR UPDATE SKIP LOCKED
)
UPDATE plugnmeet_cleanup c
SET closing = true, generation = c.generation + 1, due_at = now() + interval '2 minutes'
FROM due d WHERE c.room_id = d.room_id
RETURNING c.room_id, c.generation;
ROLLBACK;
