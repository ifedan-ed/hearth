-- The Meetings page at scale, for TestProbeMeetings: after the probe's
-- accounts and appointments.sql, on the schema before migration 00273.
-- 105,000 meetings over the last year and the next month (the first account
-- organises 5,500 of them), three accounts invited to each, 5,000 still open
-- with a room; bookings at the organiser's own link; and calendars whose
-- events rarely name a video link: 5,000 events of 1.5 KB for the first
-- account, 50 for each other one, a link in one of a hundred.
BEGIN;
WITH people AS (
    SELECT array_agg(id ORDER BY id) AS ids FROM users
), made AS (
    SELECT g, 'p' || lpad(g::text, 21, '0') AS token, CASE WHEN g > 100000 THEN ids[1] ELSE ids[(g - 1) % 200 + 1] END AS owner,
           ARRAY[ids[(g * 7) % 200 + 1], ids[(g * 11 + 3) % 200 + 1], ids[(g * 13 + 5) % 200 + 1]] AS invited,
           CASE WHEN g <= 5000 THEN now() + g * interval '8 minutes' ELSE now() - interval '1 day' - g * interval '4 minutes' END AS starts
    FROM people CROSS JOIN generate_series(1, 105000) g
), live AS (
    INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate)
    SELECT 'meeting', token, owner, 0, true, false FROM made WHERE g <= 5000 RETURNING id, name
)
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at, ended_at, invitees)
SELECT m.token, l.id, m.owner, 'Consultation ' || m.g, m.starts, m.starts + interval '45 minutes', m.starts + interval '105 minutes',
       CASE WHEN l.id IS NULL THEN m.starts + interval '105 minutes' END, m.invited
FROM made m LEFT JOIN live l ON l.name = m.token;

UPDATE appt_bookings SET booked_location = '', booked_link = 'https://meet.example.net/room' WHERE id % 3 = 0;

INSERT INTO pim_collections (owner_id, kind, uri, name, components)
SELECT id, 'calendar', 'dbscale', 'Personal', ARRAY['VEVENT'] FROM users;
INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, first_start, last_end, title, search_text)
SELECT c.id, g || '.ics', 'dbscale-' || c.id || '-' || g, md5(c.id || '-' || g), 'VEVENT',
       E'BEGIN:VCALENDAR\nBEGIN:VEVENT\nSUMMARY:Entry ' || g || E'\nDESCRIPTION:' || w.words || E'\nEND:VEVENT\nEND:VCALENDAR', 1500,
       w.starts - interval '14 hours', w.starts + interval '15 hours', 'Entry ' || g, lower('entry ' || g || ' ' || w.words)
FROM pim_collections c
CROSS JOIN LATERAL generate_series(1, CASE WHEN c.owner_id = (SELECT min(id) FROM users) THEN 5000 ELSE 50 END) g
CROSS JOIN LATERAL (SELECT repeat('Agenda and notes of the day. ', 48) || CASE WHEN g % 100 = 0 THEN 'https://us02web.zoom.us/j/' || g ELSE '' END AS words,
       now() + interval '20 days' - g * interval '105 minutes' AS starts) w
WHERE c.uri = 'dbscale';
COMMIT;
VACUUM (ANALYZE) talk_meetings, talk_rooms, appt_bookings, pim_collections, pim_objects;
