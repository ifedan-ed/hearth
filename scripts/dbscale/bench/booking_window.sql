-- ApptBookedBetween after appointments.sql. The fixed EXPLAIN parameters
-- select the first day for the busiest owner, with 39 bookings still held.
\set u random(1, 200)
\set d random(0, 2)
SELECT id, page_id, starts_at, ends_at FROM appt_bookings
WHERE owner_id = :u::bigint AND status = 'booked' AND id <> 0::bigint
  AND starts_at < timestamptz '2026-01-15 00:00:00+00' + (:d::int + 1) * interval '1 day'
  AND ends_at > timestamptz '2026-01-15 00:00:00+00' + :d::int * interval '1 day'
ORDER BY starts_at;
