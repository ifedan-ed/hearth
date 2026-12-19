-- PlugnmeetForget, including cascading session receipts. Preserve the
-- synthetic history for successive measurements.
BEGIN;
WITH forgotten AS (
    DELETE FROM plugnmeet_rooms WHERE room_id IN (
        SELECT room_id FROM plugnmeet_rooms WHERE expires_at < now() - interval '30 days'
        ORDER BY expires_at LIMIT 1000
    ) RETURNING 1
)
  SELECT count(*) FROM forgotten;
ROLLBACK;
