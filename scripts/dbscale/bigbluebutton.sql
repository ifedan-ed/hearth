-- Test database only, after fill.sql. Populate 100,000 invitations
-- before applying 251. A current pgbench database can run both halves.
BEGIN;
WITH people AS (
    SELECT array_agg(id ORDER BY id) AS ids FROM users
), invitations AS (
    SELECT g, 'b' || lpad(g::text, 21, '0') AS token, ids[(g - 1) % 200 + 1] AS owner,
        CASE WHEN g <= 5000 THEN now() + interval '1 day' + g * interval '1 minute'
             WHEN g <= 5009 THEN now() - (5010 - g) * interval '1 minute'
             WHEN g <= 5999 THEN now() - interval '1 day'
             WHEN g <= 98900 THEN now() - interval '2 days' - (g % 38000) * interval '1 minute'
             ELSE now() - interval '31 days' - g * interval '1 second' END AS expiry
    FROM people CROSS JOIN generate_series(1, 100000) AS g
), live AS (
    INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate)
    SELECT 'meeting', token, owner, 0, true, false FROM invitations WHERE g <= 5000
    RETURNING id, name
)
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at, ended_at)
SELECT i.token, l.id, i.owner, 'Consultation ' || i.g, i.expiry - interval '2 hours',
       i.expiry - interval '1 hour', i.expiry, CASE WHEN l.id IS NULL THEN i.expiry END
FROM invitations i LEFT JOIN live l ON l.name = i.token;
INSERT INTO talk_guests (room_id, name, token_hash, link)
SELECT m.room_id, 'Visitor ' || g, sha256(convert_to(m.token || '-' || g, 'UTF8')), m.token
FROM talk_meetings m CROSS JOIN generate_series(1, 10) g
WHERE m.room_id IS NOT NULL AND m.token LIKE 'b000000000000000%';
COMMIT;
ANALYZE talk_rooms, talk_meetings, talk_guests;

-- Apply migration 251 here in TestProbeBigBlueButton.
-- Server A has nine due and server B has 990 older entries. Give the
-- retention pass more than its limit of one thousand.
BEGIN;
WITH choices AS (
    SELECT id, right(token, 6)::integer AS n FROM talk_meetings WHERE token LIKE 'b000000000000000%'
)
UPDATE talk_meetings m SET bigbluebutton_room_id = lpad(to_hex(c.n), 32, '0'),
    bigbluebutton_connection_id = CASE WHEN c.n BETWEEN 5010 AND 5999 THEN repeat('b', 64) ELSE repeat('a', 64) END
FROM choices c WHERE m.id = c.id;
WITH rooms AS (
    SELECT bigbluebutton_room_id, bigbluebutton_connection_id, expires_at, right(token, 6)::integer AS n
    FROM talk_meetings WHERE token LIKE 'b000000000000000%'
)
INSERT INTO bigbluebutton_cleanup (room_id, connection_id, participant_limit, session_id, create_time,
    issued, retired, due_at, verify_after, completed_at)
SELECT bigbluebutton_room_id, bigbluebutton_connection_id, 100,
       CASE WHEN n <= 5999 THEN 'session-' || n ELSE '' END,
       CASE WHEN n <= 5999 THEN 1715261728000 + n ELSE 0 END,
       n <= 5999, n > 5000, CASE WHEN n <= 5999 THEN expires_at END,
       now() - interval '1 minute', CASE WHEN n > 5999 THEN expires_at END
FROM rooms;
COMMIT;
ANALYZE talk_meetings, bigbluebutton_cleanup;
