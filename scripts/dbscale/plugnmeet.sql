-- Test database only, after fill.sql and appointments.sql. The probe
-- stops for the migrations below. A pgbench database on the current
-- release can run the entire file after the same scale fill.
-- 100,000 invitations, of which 5,000 have a live room and 10 guests each.
BEGIN;
WITH people AS (
    SELECT array_agg(id ORDER BY id) AS ids FROM users
), invitations AS (
    SELECT g, 'm' || lpad(g::text, 21, '0') AS token, ids[(g - 1) % 200 + 1] AS owner,
        CASE WHEN g <= 5000 THEN now() + interval '1 day' + g * interval '1 minute'
             WHEN g <= 5009 THEN now() - (5010 - g) * interval '1 minute'
             WHEN g <= 5999 THEN now() - interval '1 day'
             WHEN g <= 99975 THEN now() - interval '2 days' - (g % 38000) * interval '1 minute'
             ELSE now() - interval '31 days' - g * interval '1 second' END AS expiry
    FROM people CROSS JOIN generate_series(1, 100000) AS g
), live AS (
    INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate)
    SELECT 'meeting', token, owner, 0, true, false FROM invitations WHERE g <= 5000
    RETURNING id, name
)
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at, ended_at, created_at)
SELECT i.token, l.id, i.owner, 'Consultation ' || i.g, i.expiry - interval '2 hours',
       i.expiry - interval '1 hour', i.expiry, CASE WHEN l.id IS NULL THEN i.expiry END,
       i.expiry - interval '7 days'
FROM invitations i LEFT JOIN live l ON l.name = i.token;

WITH guests AS (
    INSERT INTO talk_guests (room_id, name, token_hash, link)
    SELECT m.room_id, 'Visitor ' || g, sha256(convert_to(m.token || '-' || g, 'UTF8')), m.token
    FROM talk_meetings m CROSS JOIN generate_series(1, 10) g
    WHERE m.room_id IS NOT NULL AND m.token LIKE 'm000000000000000%'
    RETURNING id, room_id, name
)
INSERT INTO talk_meeting_waits (room_id, who, name, state)
SELECT room_id, -id, name,
       CASE WHEN name = 'Visitor 10' THEN 'waiting' WHEN name = 'Visitor 9' THEN 'refused' ELSE 'admitted' END
FROM guests;
COMMIT;
ANALYZE talk_rooms, talk_meetings, talk_guests, talk_meeting_waits;

-- Apply migration 244 here in TestProbePlugNmeet.
BEGIN;
WITH choices AS (
    SELECT owner_id, expires_at, token, right(token, 6)::int AS g
    FROM talk_meetings WHERE token LIKE 'm000000000000000%'
)
INSERT INTO plugnmeet_rooms (room_id, connection_id, owner_id, policy, expires_at, sid)
SELECT md5(token),
       CASE WHEN g BETWEEN 4001 AND 5000 OR g BETWEEN 5010 AND 5999 OR g = 100000
            THEN repeat('b', 64) ELSE repeat('a', 64) END,
       owner_id, 'meeting/100/false', expires_at, 'session-' || g
FROM choices;

-- Room 1 was reopened after its old sid ended. Room 2 has ended even
-- though the invitation is still open. Expired rooms have receipts too.
INSERT INTO plugnmeet_ends (connection_id, event_id, room_id, sid, received_at)
SELECT connection_id, 'event-' || sid, room_id,
       CASE WHEN sid='session-1' THEN 'prior-session' ELSE sid END, least(expires_at, now())
FROM plugnmeet_rooms WHERE expires_at < now() OR sid IN ('session-1', 'session-2');
COMMIT;
ANALYZE plugnmeet_rooms, plugnmeet_ends;

-- Apply migration 246 here in TestProbePlugNmeet.
BEGIN;
-- On a database already at 246 supply the same rows the real migration
-- backfilled in the probe. Do not mask a short backfill in the probe.
INSERT INTO plugnmeet_cleanup (room_id, connection_id, issued_sid, due_at)
SELECT room_id, connection_id, sid, expires_at FROM plugnmeet_rooms
WHERE NOT EXISTS (SELECT 1 FROM plugnmeet_cleanup);
UPDATE talk_meetings m SET plugnmeet_room_id = r.room_id, plugnmeet_connection_id = r.connection_id
FROM plugnmeet_rooms r WHERE r.room_id = md5(m.token);

-- Connection A has nine due (5001-5009). Connection B has 991 older,
-- including one outstanding beyond retention. Keep idle polling distinct
-- from the backlog and make accidental cross-account claims observable.
UPDATE plugnmeet_cleanup c SET retired = true, issued_sid = NULL, completed_at = r.expires_at, due_at = NULL
FROM plugnmeet_rooms r WHERE c.room_id = r.room_id
  AND substring(r.sid FROM 9)::int BETWEEN 6000 AND 99999;
COMMIT;
ANALYZE talk_meetings, plugnmeet_cleanup;
