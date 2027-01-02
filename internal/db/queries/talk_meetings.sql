-- Talk meetings (internal/talk meetings.go): a Standard room of kind
-- "meeting" with no members, reached by its link's token.

-- A meeting's room: Standard, no members, never rotated (it has no keys).
-- name: TalkCreateMeetingRoom :one
INSERT INTO talk_rooms (kind, name, created_by, members, standard, rotate) VALUES ('meeting', @name, @created_by, 0, true, false) RETURNING id;

-- name: TalkCreateMeeting :one
INSERT INTO talk_meetings (token, room_id, owner_id, title, starts_at, ends_at, expires_at, plugnmeet_connection_id, plugnmeet_room_id,
    conference_provider, conference_connection_id, bigbluebutton_connection_id, bigbluebutton_room_id, jitsi_connection_id, jitsi_room_id,
    plugnmeet_recording, bigbluebutton_recording)
VALUES (@token, @room_id, @owner_id, @title, @starts_at, sqlc.narg(ends_at), sqlc.narg(expires_at), sqlc.narg(plugnmeet_connection_id), sqlc.narg(plugnmeet_room_id),
    sqlc.narg(conference_provider), sqlc.narg(conference_connection_id), sqlc.narg(bigbluebutton_connection_id), sqlc.narg(bigbluebutton_room_id),
    sqlc.narg(jitsi_connection_id), sqlc.narg(jitsi_room_id), @plugnmeet_recording, @bigbluebutton_recording)
RETURNING *;

-- Only trusted Calendar and appointment creation paths can bind a new
-- link. An authoritative booking may restore a disappeared object.
-- name: TalkBindEvent :exec
INSERT INTO talk_meeting_events (meeting_id, object_id)
SELECT m.id, @object_id::bigint FROM talk_meetings m
WHERE m.token = @token AND m.owner_id = @owner_id AND m.ended_at IS NULL
ON CONFLICT (meeting_id) DO UPDATE SET object_id = excluded.object_id
WHERE NOT EXISTS (SELECT 1 FROM pim_objects o WHERE o.id = talk_meeting_events.object_id);

-- Same-UID MOVE overwrite can replace the original object id.
-- name: TalkMoveEventBinding :exec
UPDATE talk_meeting_events b SET object_id = @object_id
FROM talk_meetings m WHERE m.token = @token AND b.meeting_id = m.id AND b.object_id = @replaced_id::bigint;

-- Imported markers are not evidence of ownership. Old Talk invitations
-- made before the binding table keep their organiser check.
-- name: TalkCalendarOwner :one
SELECT m.owner_id FROM talk_meetings m
LEFT JOIN talk_meeting_events b ON b.meeting_id = m.id
WHERE m.token = @token AND m.ended_at IS NULL AND
    (b.object_id = @object_id::bigint OR
      (b.meeting_id IS NULL AND m.plugnmeet_connection_id IS NULL
       AND m.conference_provider IS NULL AND m.bigbluebutton_connection_id IS NULL AND m.jitsi_connection_id IS NULL
       AND m.owner_id IN (@calendar_owner::bigint, @actor::bigint)));

-- owner_disabled: their account is switched off, and their meetings with it.
-- name: TalkMeetingByToken :one
SELECT m.*, coalesce(u.display_name, '')::text AS owner_display, coalesce(u.username, '')::text AS owner_username,
    (u.disabled_at IS NOT NULL)::boolean AS owner_disabled
FROM talk_meetings m LEFT JOIN users u ON u.id = m.owner_id
WHERE m.token = $1;

-- An organiser's own meetings by their tokens, for a list of bookings:
-- the same row as TalkMeetingByToken's.
-- name: TalkOwnMeetings :many
SELECT m.*, coalesce(u.display_name, '')::text AS owner_display, coalesce(u.username, '')::text AS owner_username,
    (u.disabled_at IS NOT NULL)::boolean AS owner_disabled
FROM talk_meetings m LEFT JOIN users u ON u.id = m.owner_id
WHERE m.token = ANY(@tokens::text[]) AND m.owner_id = @owner_id;

-- Calendar holds the original object by its previous ETag. Keep End
-- from closing the invitation until the time change commits. Check the
-- expiry against the database clock after acquiring the shared lock.
-- name: TalkBookingInvitationOpen :one
SELECT (held.expires_at IS NULL OR held.expires_at > clock_timestamp())::boolean AS available
FROM (
    SELECT m.expires_at FROM talk_meetings m
    WHERE m.token = $1 AND m.ended_at IS NULL AND m.room_id IS NOT NULL
    FOR SHARE OF m
) AS held;

-- The event moved (or its title changed): its times, and when the link
-- stops. The organiser's own time stays unless the event now starts after
-- it, when the default (the end and an hour) takes its place. Only the
-- organiser's own, open meeting.
-- invitees: the Hearth people among the event's attendees (the lobby lets
-- them in without waiting).
-- A calendar hook can be delayed by other hooks or attendee lookups.
-- Lock the exact indexed version before updating the invitation. A MOVE
-- can change the calendar (and floating times) without changing the ETag.
-- Only direct schedules without a calendar omit the object id.
-- A booking normally sets its time in the reservation transaction.
-- Its calendar copy may carry newer invitees or a title. Skip an
-- identical copy. Only a legacy Talk booking can rely on this hook
-- to set a different slot, subject to the reservation check below.
-- An earlier owner edit can still have the latest ETag while a booking
-- move is preparing its calendar write. Lock the object first, then
-- the matching reservation by unique UID, then the meeting. Appointments
-- follows genuine owner time changes before this hook. Ordinary calendar
-- events never look up a reservation. The booking tracks the first
-- occurrence if an owner later makes a native Talk event repeat.
-- name: TalkScheduleMeeting :one
UPDATE talk_meetings SET title = @title, starts_at = @starts_at, ends_at = sqlc.narg(ends_at), invitees = @invitees::bigint[], repeats = @repeats::boolean,
    plugnmeet_room_id = CASE WHEN plugnmeet_connection_id IS NOT NULL AND
        (starts_at IS DISTINCT FROM @starts_at OR ends_at IS DISTINCT FROM sqlc.narg(ends_at)
         OR title IS DISTINCT FROM @title OR invitees IS DISTINCT FROM @invitees::bigint[])
        THEN @next_room_id::text ELSE plugnmeet_room_id END,
    bigbluebutton_room_id = CASE WHEN bigbluebutton_connection_id IS NOT NULL AND
        (starts_at IS DISTINCT FROM @starts_at OR ends_at IS DISTINCT FROM sqlc.narg(ends_at)
         OR title IS DISTINCT FROM @title OR invitees IS DISTINCT FROM @invitees::bigint[])
        THEN @next_room_id::text ELSE bigbluebutton_room_id END,
    jitsi_room_id = CASE WHEN jitsi_connection_id IS NOT NULL AND
        (starts_at IS DISTINCT FROM @starts_at OR ends_at IS DISTINCT FROM sqlc.narg(ends_at)
         OR title IS DISTINCT FROM @title OR invitees IS DISTINCT FROM @invitees::bigint[])
        THEN @next_room_id::text ELSE jitsi_room_id END,
    until_at = CASE WHEN until_at IS NOT NULL AND until_at > @starts_at THEN until_at END,
    expires_at = CASE WHEN until_at IS NOT NULL AND until_at > @starts_at THEN until_at
        ELSE sqlc.narg(ends_at)::timestamptz + make_interval(secs => @grace::float8) END
WHERE talk_meetings.token = @token AND talk_meetings.owner_id = @owner_id AND talk_meetings.ended_at IS NULL
  AND CASE
    WHEN NOT @booking_move::boolean THEN true
    WHEN starts_at = @starts_at AND ends_at IS NOT DISTINCT FROM sqlc.narg(ends_at)::timestamptz
      THEN title IS DISTINCT FROM @title OR invitees IS DISTINCT FROM @invitees::bigint[] OR repeats IS DISTINCT FROM @repeats::boolean
    ELSE plugnmeet_connection_id IS NULL AND conference_provider IS NULL AND bigbluebutton_connection_id IS NULL
      AND jitsi_connection_id IS NULL
  END
  AND (sqlc.narg(expected_object_id)::bigint IS NULL OR EXISTS (
    SELECT 1 FROM (
      SELECT o.uid, o.uri FROM pim_objects o
      WHERE o.id = sqlc.narg(expected_object_id)::bigint AND o.collection_id = @expected_collection_id::bigint
        AND o.etag = @expected_etag::text
      FOR SHARE OF o
    ) AS src
    WHERE CASE WHEN starts_with(src.uid, 'appt-') THEN coalesce((
      SELECT b.status = 'booked' AND b.starts_at = @starts_at::timestamptz
        AND b.ends_at IS NOT DISTINCT FROM coalesce(sqlc.narg(first_end)::timestamptz, sqlc.narg(ends_at)::timestamptz)
        AND b.calendar_id IS NOT DISTINCT FROM @expected_collection_id::bigint AND b.event_uri = src.uri
      FROM appt_bookings b
      WHERE b.event_uid = src.uid AND b.owner_id = @owner_id::bigint AND b.meeting = @token::text
      FOR SHARE OF b
    ), true) ELSE true END
  ))
RETURNING *;

-- A new version may have put the invitation back. Only fetch the
-- calendar text when the hook's version has already been superseded.
-- name: TalkMeetingEventForEnd :one
SELECT CASE WHEN o.collection_id = @expected_collection_id::bigint AND o.etag = @expected_etag::text
    THEN '' ELSE o.data END::text AS changed_data
FROM pim_objects o WHERE o.id = @object_id::bigint FOR SHARE OF o;

-- The original object disappeared. A same-UID overwrite or a restored
-- booking may have transferred its link to a replacement in the meantime.
-- name: TalkMeetingEventBinding :one
SELECT object_id FROM talk_meeting_events WHERE meeting_id = $1 FOR SHARE;

-- The stored calendar event a meeting belongs to.
-- name: TalkMeetingEventData :one
SELECT o.data FROM talk_meeting_events b JOIN pim_objects o ON o.id = b.object_id WHERE b.meeting_id = $1;

-- A booking moves under the owner's lock. Guard the prior slot and
-- original binding, preserve the current invitation/title, and retire
-- any previously opened room even if updating the calendar later fails.
-- name: TalkRescheduleConference :execrows
UPDATE talk_meetings SET starts_at = sqlc.arg(starts_at), ends_at = sqlc.arg(ends_at)::timestamptz,
    plugnmeet_room_id = CASE WHEN plugnmeet_connection_id IS NOT NULL AND
        (starts_at IS DISTINCT FROM sqlc.arg(starts_at) OR ends_at IS DISTINCT FROM sqlc.arg(ends_at)::timestamptz)
        THEN sqlc.arg(next_room_id)::text ELSE plugnmeet_room_id END,
    bigbluebutton_room_id = CASE WHEN bigbluebutton_connection_id IS NOT NULL AND
        (starts_at IS DISTINCT FROM sqlc.arg(starts_at) OR ends_at IS DISTINCT FROM sqlc.arg(ends_at)::timestamptz)
        THEN sqlc.arg(next_room_id)::text ELSE bigbluebutton_room_id END,
    jitsi_room_id = CASE WHEN jitsi_connection_id IS NOT NULL AND
        (starts_at IS DISTINCT FROM sqlc.arg(starts_at) OR ends_at IS DISTINCT FROM sqlc.arg(ends_at)::timestamptz)
        THEN sqlc.arg(next_room_id)::text ELSE jitsi_room_id END,
    until_at = CASE WHEN until_at IS NOT NULL AND until_at > sqlc.arg(starts_at) THEN until_at END,
    expires_at = CASE WHEN until_at IS NOT NULL AND until_at > sqlc.arg(starts_at) THEN until_at
        ELSE sqlc.arg(ends_at)::timestamptz + make_interval(secs => sqlc.arg(grace)::float8) END
WHERE token = sqlc.arg(token) AND owner_id = sqlc.arg(owner_id) AND ended_at IS NULL AND room_id IS NOT NULL
    AND expires_at > clock_timestamp() AND starts_at = sqlc.arg(previous_start)::timestamptz AND ends_at = sqlc.arg(previous_end)::timestamptz
    AND plugnmeet_connection_id IS NOT DISTINCT FROM sqlc.narg(plugnmeet_connection_id)::text
    AND bigbluebutton_connection_id IS NOT DISTINCT FROM sqlc.narg(bigbluebutton_connection_id)::text
    AND jitsi_connection_id IS NOT DISTINCT FROM sqlc.narg(jitsi_connection_id)::text
    AND conference_provider IS NOT DISTINCT FROM sqlc.narg(conference_provider)::text
    AND conference_connection_id IS NOT DISTINCT FROM sqlc.narg(conference_connection_id)::text;

-- The organiser's own time for the link to stop (NULL: back to the
-- default, the end and the grace).
-- name: TalkMeetingUntil :one
UPDATE talk_meetings SET until_at = sqlc.narg(until_at),
    plugnmeet_room_id = CASE WHEN plugnmeet_connection_id IS NOT NULL AND until_at IS DISTINCT FROM sqlc.narg(until_at)
        THEN @next_room_id::text ELSE plugnmeet_room_id END,
    bigbluebutton_room_id = CASE WHEN bigbluebutton_connection_id IS NOT NULL AND until_at IS DISTINCT FROM sqlc.narg(until_at)
        THEN @next_room_id::text ELSE bigbluebutton_room_id END,
    jitsi_room_id = CASE WHEN jitsi_connection_id IS NOT NULL AND until_at IS DISTINCT FROM sqlc.narg(until_at)
        THEN @next_room_id::text ELSE jitsi_room_id END,
    expires_at = coalesce(sqlc.narg(until_at)::timestamptz, ends_at + make_interval(secs => @grace::float8))
WHERE token = @token AND owner_id = @owner_id AND ended_at IS NULL
RETURNING *;

-- The organiser allows recording in a plugNmeet or BigBlueButton
-- meeting, or stops allowing it. The provider room's policy changes with it, so a change
-- moves the meeting to a new room (an open session there is closed by
-- the retire trigger); asking for what is already set changes nothing.
-- name: TalkMeetingRecording :one
UPDATE talk_meetings SET
    plugnmeet_recording = CASE WHEN plugnmeet_connection_id IS NOT NULL THEN @recording::boolean ELSE false END,
    bigbluebutton_recording = CASE WHEN bigbluebutton_connection_id IS NOT NULL THEN @recording::boolean ELSE false END,
    plugnmeet_room_id = CASE WHEN plugnmeet_connection_id IS NOT NULL AND plugnmeet_recording IS DISTINCT FROM @recording::boolean
        THEN @next_room_id::text ELSE plugnmeet_room_id END,
    bigbluebutton_room_id = CASE WHEN bigbluebutton_connection_id IS NOT NULL AND bigbluebutton_recording IS DISTINCT FROM @recording::boolean
        THEN @next_room_id::text ELSE bigbluebutton_room_id END
WHERE token = @token AND owner_id = @owner_id AND ended_at IS NULL
  AND (plugnmeet_connection_id IS NOT NULL OR bigbluebutton_connection_id IS NOT NULL)
RETURNING id;

-- Ending: the row says it ended and lets go of its room, which the caller
-- deletes in the same transaction. Gives the room (NULL: ended already).
-- name: TalkEndMeeting :one
WITH was AS (SELECT id, room_id FROM talk_meetings WHERE talk_meetings.id = @id AND ended_at IS NULL FOR UPDATE)
UPDATE talk_meetings m SET ended_at = now(), room_id = NULL FROM was WHERE m.id = was.id
RETURNING was.room_id;

-- The due list is a snapshot. Recheck under the row lock in case an
-- organiser extended the invitation or moved it while the job waited.
-- name: TalkEndMeetingDue :one
WITH was AS (
    SELECT id, room_id FROM talk_meetings
    WHERE talk_meetings.id = @id AND ended_at IS NULL AND expires_at <= now() FOR UPDATE
)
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
    asked_at = CASE WHEN w.seen_at < now() - interval '1 minute' THEN now() ELSE w.asked_at END,
    told = w.told AND w.seen_at >= now() - interval '1 minute'
RETURNING state, (asked_at = seen_at)::boolean AS fresh, told;

-- A visitor who stopped waiting: off the list at once, as one gone quiet
-- is after 20 seconds. Their row stays, so knocking again within the
-- minute does not notify the organiser twice.
-- name: TalkMeetingUnknock :execrows
UPDATE talk_meeting_waits SET seen_at = now() - interval '20 seconds'
WHERE room_id = $1 AND who = $2 AND state = 'waiting' AND seen_at > now() - interval '20 seconds';

-- The organiser is to be notified of this visitor: marked, unless they
-- were already told of someone who still waits. No row: they were.
-- name: TalkMeetingTell :execrows
UPDATE talk_meeting_waits w SET told = true
WHERE w.room_id = @room_id AND w.who = @who AND w.state = 'waiting' AND NOT w.told
  AND NOT EXISTS (SELECT 1 FROM talk_meeting_waits o WHERE o.room_id = w.room_id AND o.told
    AND o.state = 'waiting' AND o.seen_at > now() - interval '20 seconds');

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

-- Turning named people away, whether they wait, were let in or came
-- straight in: the meeting's own guests, and accounts that knocked or are
-- in its call. Gives those it holds for.
-- name: TalkMeetingRefuse :many
INSERT INTO talk_meeting_waits AS w (room_id, who, name, state)
SELECT @room_id::bigint, -g.id, g.name, 'refused' FROM talk_guests g
WHERE g.room_id = @room_id::bigint AND -g.id = ANY(@who::bigint[])
UNION ALL
SELECT @room_id::bigint, u.id, coalesce(nullif(u.display_name, ''), u.username), 'refused' FROM users u
WHERE u.id = ANY(@who::bigint[]) AND (
    EXISTS (SELECT 1 FROM talk_meeting_waits o WHERE o.room_id = @room_id::bigint AND o.who = u.id)
    OR EXISTS (SELECT 1 FROM talk_calls c WHERE c.room_id = @room_id::bigint AND c.ended_at IS NULL AND u.id = ANY(c.people)))
ON CONFLICT (room_id, who) DO UPDATE SET state = 'refused'
RETURNING w.who;

-- Whether someone who came into a call was turned away from its meeting
-- (a join ticket outlives the decision by minutes), never the organiser
-- or an invited person; or is not in the chat any more, or disabled.
-- name: TalkCallRefused :one
SELECT (EXISTS (SELECT 1 FROM talk_calls c
    JOIN talk_meetings m ON m.room_id = c.room_id
    JOIN talk_meeting_waits w ON w.room_id = c.room_id AND w.who = @who::bigint AND w.state = 'refused'
    WHERE c.id = @call::bigint AND m.owner_id <> @who::bigint AND NOT m.invitees @> ARRAY[@who::bigint])
  OR EXISTS (SELECT 1 FROM talk_calls c JOIN talk_rooms r ON r.id = c.room_id AND r.kind <> 'meeting'
    WHERE c.id = @call::bigint AND NOT EXISTS (SELECT 1 FROM talk_members t WHERE t.room_id = c.room_id AND t.user_id = @who::bigint))
  OR EXISTS (SELECT 1 FROM users u WHERE u.id = @who::bigint AND u.kind <> 'remote' AND u.disabled_at IS NOT NULL))::boolean;

-- name: TalkMeetingUsesPlugNmeet :one
SELECT EXISTS(SELECT 1 FROM talk_meetings WHERE token = $1 AND plugnmeet_connection_id IS NOT NULL)::boolean;

-- name: TalkMeetingUsesProvider :one
SELECT EXISTS(SELECT 1 FROM talk_meetings WHERE token = $1 AND (plugnmeet_connection_id IS NOT NULL
    OR conference_provider IS NOT NULL OR bigbluebutton_connection_id IS NOT NULL OR jitsi_connection_id IS NOT NULL))::boolean;

-- name: TalkMeetingHostEnabled :one
SELECT EXISTS(SELECT 1 FROM users WHERE id = $1 AND kind = 'user' AND disabled_at IS NULL)::boolean;
