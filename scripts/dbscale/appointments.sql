-- On the test machine only, after fill.sql.
--   docker exec -i CONTAINER psql -U hearth -d hearth -X -v ON_ERROR_STOP=1 < scripts/dbscale/appointments.sql
-- Two pages per owner and 100,050 bookings. The first owner has a long
-- history (10,500 bookings), the other 199 have 450 apiece. Starting at
-- midnight every fifth slot is cancelled. Both pages affect free/busy.
BEGIN;
INSERT INTO appt_pages (owner_id, slug, title, rules)
SELECT u.id, 'dbscale-' || u.id || '-' || g, 'Meet ' || g, '{}'::jsonb
FROM users u CROSS JOIN generate_series(1, 2) g;

WITH owners AS (
    SELECT id, row_number() OVER (ORDER BY id) AS n FROM users
), slots AS (
    SELECT u.id AS owner_id, g, 'dbscale-' || u.id || '-' || g AS uid,
           timestamptz '2026-01-15 00:00:00+00' + g * interval '30 minutes' AS starts_at,
           abs(g) % 5 = 4 AS cancelled
    FROM owners u CROSS JOIN LATERAL generate_series(
        CASE WHEN u.n = 1 THEN -10000 ELSE -250 END, CASE WHEN u.n = 1 THEN 499 ELSE 199 END
    ) g
)
INSERT INTO appt_bookings (page_id, owner_id, title, starts_at, ends_at, name, email, zone,
                           status, token_hash, event_uid, event_uri, created_at, cancelled_at)
SELECT p.id, s.owner_id, p.title, s.starts_at, s.starts_at + interval '30 minutes',
       'Visitor', 'visitor@example.invalid', 'UTC', CASE WHEN s.cancelled THEN 'cancelled' ELSE 'booked' END,
       sha256(s.uid::bytea), s.uid, s.uid || '.ics', s.starts_at - interval '7 days',
       CASE WHEN s.cancelled THEN s.starts_at - interval '1 day' END
FROM slots s JOIN appt_pages p ON p.owner_id = s.owner_id
 AND p.slug = 'dbscale-' || s.owner_id || '-' || (1 + abs(s.g) % 2)
ORDER BY s.owner_id, s.g;
COMMIT;
ANALYZE appt_pages, appt_bookings;
