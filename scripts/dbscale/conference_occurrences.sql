-- Synthetic test database only, after fill.sql and conference_connections.sql.
-- Leave 100,000 existing Talk links unmodified across migration 250.
WITH people AS (
    SELECT array_agg(id ORDER BY id) AS ids FROM users
), invitations AS (
    SELECT n, 'l' || lpad(n::text, 21, '0') AS token, ids[(n-1)%200+1] AS owner
    FROM people CROSS JOIN generate_series(1,100000) n
), live AS (
    INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate)
    SELECT 'meeting', token, owner, 0, true, false FROM invitations WHERE n<=5000
    RETURNING id, name
)
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at, ended_at)
SELECT i.token, r.id, i.owner, 'Legacy ' || i.n,
    CASE WHEN r.id IS NULL THEN now()-interval '2 days' ELSE now()+interval '1 day' END,
    CASE WHEN r.id IS NULL THEN now()-interval '47 hours' ELSE now()+interval '25 hours' END,
    CASE WHEN r.id IS NULL THEN now()-interval '46 hours' ELSE now()+interval '26 hours' END,
    CASE WHEN r.id IS NULL THEN now()-interval '46 hours' END
FROM invitations i LEFT JOIN live r ON r.name=i.token;
ANALYZE talk_meetings;

-- Apply migration 250 here in TestProbeConferenceOccurrences.
-- 5,000 active reservations use the actual insert and queue triggers.
-- A further 95,000 retired occurrences have outlived their invitations.
WITH people AS (
    SELECT array_agg(id ORDER BY id) AS ids FROM users
), invitations AS (
    SELECT n, 'q' || lpad(n::text, 21, '0') AS token, ids[(n-1)%200+1] AS owner,
        (ARRAY['zoom','google_meet','teams'])[(n-1)%3+1] AS provider
    FROM people CROSS JOIN generate_series(1,5000) n
), live AS (
    INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate)
    SELECT 'meeting', token, owner, 0, true, false FROM invitations
    RETURNING id, name
)
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at,
    conference_provider, conference_connection_id)
SELECT i.token, r.id, i.owner, 'Conference ' || i.n,
    now()+interval '1 day',now()+interval '25 hours',now()+interval '26 hours',
    i.provider, left(i.provider,1) || lpad(i.owner::text,42,'0')
FROM invitations i JOIN live r ON r.name=i.token;
-- No real links, access tokens or account identifiers.
UPDATE conference_occurrences SET state='ready', applied_revision=revision, due_at=NULL,
    remote_id=meeting_id::text, guest_sealed=decode(repeat(md5(meeting_id::text),12),'hex')
WHERE state='pending';
INSERT INTO conference_occurrences (meeting_id, owner_id, provider, connection_id, revision,
    remote_id, retired, state, due_at, completed_at)
SELECT 10000000+n, (n-1)%200+1, 'zoom', 'z' || lpad(((n-1)%200+1)::text,42,'0'), 3,
    (10000000+n)::text, true, 'retired', NULL, now() - (n%29)*interval '1 day'
FROM generate_series(1,95000) n;
ANALYZE conference_occurrences, talk_meetings;

-- Queue work here after measuring idle ConferenceClaim.
UPDATE conference_occurrences SET state='pending', due_at=now() - interval '1 minute'
WHERE NOT retired AND meeting_id IN (
    SELECT id FROM talk_meetings WHERE conference_provider IS NOT NULL AND token > 'q000000000000000000010'
    ORDER BY token LIMIT 1000
);
UPDATE conference_occurrences SET completed_at=now()-interval '31 days'
WHERE meeting_id > 10094975;
ANALYZE conference_occurrences;
