-- Talk meetings (internal/talk meetings.go): a Standard room of kind
-- "meeting" with no members, reached by its link's token.

-- A meeting's room: Standard, no members, never rotated (it has no keys).
-- name: TalkCreateMeetingRoom :one
INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate) VALUES ('meeting', @name, @created_by, 0, true, false) RETURNING id;

-- name: TalkCreateMeeting :one
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at, plugnmeet_connection_id, plugnmeet_room_id)
VALUES (@token, @room_id, @owner_id, @title, @starts_at, sqlc.narg(ends_at), sqlc.narg(expires_at), sqlc.narg(plugnmeet_connection_id), sqlc.narg(plugnmeet_room_id))
RETURNING *;

-- name: TalkMeetingByToken :one
SELECT m.*, coalesce(u.display_name, '')::text AS owner_display, coalesce(u.username, '')::text AS owner_username
FROM talk_meetings m LEFT JOIN users u ON u.id = m.owner_id
WHERE m.token = $1;

-- The event moved (or its title changed): its times, and when the link
-- stops. The organiser's own time stays unless the event now starts after
-- it, when the default (the end and an hour) takes its place. Only the
-- organiser's own, open meeting.
-- invitees: the Hearth people among the event's attendees (the lobby lets
-- them in without waiting).
-- name: TalkScheduleMeeting :one
UPDATE talk_meetings SET title = @title, starts_at = @starts_at, ends_at = sqlc.narg(ends_at), invitees = @invitees::bigint[],
    plugnmeet_room_id = CASE WHEN plugnmeet_connection_id IS NOT NULL AND
        (starts_at IS DISTINCT FROM @starts_at OR ends_at IS DISTINCT FROM sqlc.narg(ends_at)
         OR title IS DISTINCT FROM @title OR invitees IS DISTINCT FROM @invitees::bigint[])
        THEN @next_room_id::text ELSE plugnmeet_room_id END,
    until_at = CASE WHEN until_at IS NOT NULL AND until_at > @starts_at THEN until_at END,
    expires_at = CASE WHEN until_at IS NOT NULL AND until_at > @starts_at THEN until_at
        ELSE sqlc.narg(ends_at)::timestamptz + make_interval(secs => @grace::float8) END
WHERE token = @token AND owner_id = @owner_id AND ended_at IS NULL
RETURNING *;

-- The organiser's own time for the link to stop (NULL: back to the
-- default, the end and the grace).
-- name: TalkMeetingUntil :one
UPDATE talk_meetings SET until_at = sqlc.narg(until_at),
    plugnmeet_room_id = CASE WHEN plugnmeet_connection_id IS NOT NULL AND until_at IS DISTINCT FROM sqlc.narg(until_at)
        THEN @next_room_id::text ELSE plugnmeet_room_id END,
    expires_at = coalesce(sqlc.narg(until_at)::timestamptz, ends_at + make_interval(secs => @grace::float8))
WHERE token = @token AND owner_id = @owner_id AND ended_at IS NULL
RETURNING *;

-- Ending: the row says it ended and lets go of its room, which the caller
-- deletes in the same transaction. Gives the room (NULL: ended already).
-- name: TalkEndMeeting :one
WITH was AS (SELECT id, room_id FROM talk_meetings WHERE talk_meetings.id = @id AND ended_at IS NULL FOR UPDATE)
UPDATE talk_meetings m SET ended_at = now(), room_id = NULL FROM was WHERE m.id = was.id
RETURNING was.room_id;

-- name: TalkDeleteMeetingRoom :exec
DELETE FROM talk_rooms WHERE id = $1 AND kind = 'meeting';

-- Meetings whose time is up (the ending job, each minute): the due index.
-- name: TalkMeetingsDue :many
SELECT id FROM talk_meetings
WHERE ended_at IS NULL AND expires_at IS NOT NULL AND expires_at <= now()
ORDER BY expires_at LIMIT 200;

-- Ended meetings forgotten after the days kept: the ended index.
-- name: TalkForgetMeetings :execrows
DELETE FROM talk_meetings WHERE ended_at IS NOT NULL AND ended_at < now() - make_interval(days => @days::int);

-- A guest of a meeting by their token, while the meeting is open: the
-- guest came by this meeting's link (talk_guests.link holds its token).
-- name: TalkMeetingGuest :one
SELECT g.id, g.name FROM talk_guests g
JOIN talk_meetings m ON m.room_id = g.room_id AND m.token = g.link
WHERE g.token_hash = @token_hash AND m.token = @meeting AND m.ended_at IS NULL;

-- The lobby (internal/talk lobby.go).

-- "Let people in directly", the organiser's switch on their open meeting.
-- name: TalkMeetingDoor :one
UPDATE talk_meetings SET open_door = @open_door
WHERE token = @token AND owner_id = @owner_id AND ended_at IS NULL
RETURNING *;

-- A visitor knocking: their row (a first knock waits), its name and when
-- they last knocked. Gives what was decided and whether this knock is
-- the first, so the people who let others in hear of a newcomer once.
-- name: TalkMeetingKnock :one
INSERT INTO talk_meeting_waits AS w (room_id, who, name) VALUES (@room_id, @who, @name)
ON CONFLICT (room_id, who) DO UPDATE SET name = EXCLUDED.name, seen_at = now(),
    -- Knocking again after a long silence is asking again: back on top.
    asked_at = CASE WHEN w.seen_at < now() - interval '1 minute' THEN now() ELSE w.asked_at END
RETURNING state, (asked_at = seen_at)::boolean AS fresh;

-- The visitor's decision, if they ever knocked.
-- name: TalkMeetingWaitState :one
SELECT state FROM talk_meeting_waits WHERE room_id = $1 AND who = $2;

-- Those waiting now: knocked within the last 20 seconds (the waiting page
-- knocks every few), longest waiting first.
-- name: TalkMeetingWaiting :many
SELECT who, name, asked_at FROM talk_meeting_waits
WHERE room_id = $1 AND state = 'waiting' AND seen_at > now() - interval '20 seconds'
ORDER BY asked_at, who LIMIT 100;

-- Letting in or turning away: only those still waiting (all of them for
-- an empty list).
-- name: TalkMeetingDecide :execrows
UPDATE talk_meeting_waits SET state = @state
WHERE room_id = @room_id AND state = 'waiting' AND (cardinality(@who::bigint[]) = 0 OR who = ANY(@who::bigint[]));


-- name: TalkMeetingUsesPlugNmeet :one
SELECT EXISTS(SELECT 1 FROM talk_meetings WHERE token = $1 AND plugnmeet_connection_id IS NOT NULL)::boolean;

-- name: TalkMeetingHostEnabled :one
SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND kind = 'user' AND disabled_at IS NULL)::boolean;
