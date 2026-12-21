-- BigBlueButtonPurgeCleanup. Repeat on the same expired receipts.
BEGIN;
WITH purged AS (
    DELETE FROM bigbluebutton_cleanup c WHERE c.room_id IN (
        SELECT p.room_id FROM bigbluebutton_cleanup p
        WHERE p.completed_at IS NOT NULL AND p.completed_at < now() - interval '30 days'
        ORDER BY p.completed_at LIMIT 1000
    ) AND c.completed_at IS NOT NULL AND c.completed_at < now() - interval '30 days'
    RETURNING 1
)
  SELECT count(*) FROM purged;
ROLLBACK;
