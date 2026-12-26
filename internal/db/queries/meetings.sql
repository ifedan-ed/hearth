-- The Meetings page (internal/meetings): coming and past meetings of one
-- person, from three places: Hearth's own meetings (talk_meetings, all
-- services), bookings held at the organiser's own link, and events in the
-- person's own calendars that name a video link Hearth did not make.

-- What is over, newest first, a page at a time from a cursor (the last row
-- seen: its time, its source and its id). Each branch reads one index from
-- the cursor back and stops at a page, so a long history costs nothing.
-- src: 1 a meeting, 2 one time of a series, 3 a booking, 4 an event; id is
-- the row's in its own table.
-- A single meeting is over when it ended or its time is up and nobody is
-- in its call. One cancelled before it began, with nobody ever in it, was
-- never held and is in neither list.
-- A calendar object's span is widened by 14 hours each way for floating
-- times (internal/pim bounds), which the last branch takes off again.
-- like is '%' when nothing is looked for. Whether anybody came is asked as
-- a value, one row by its index: as EXISTS Postgres reads the whole table
-- of times into memory instead. The events come by pim_objects_video, whose
-- condition the statement repeats.
-- What the person removed from the page is left out here and not after, so
-- that a page stays full: NOT IN reads their few rows once and leaves each
-- branch's index and order alone, which NOT EXISTS, a join, need not.
-- name: MeetingsPast :many
SELECT seen.src::int AS src, seen.id::bigint AS id, seen.at::timestamptz AS at FROM (
    (SELECT 1 AS src, m.id, m.starts_at AS at FROM talk_meetings m
     WHERE m.owner_id = sqlc.arg(user_id)::bigint AND NOT m.interview AND NOT m.repeats AND m.ends_at IS NOT NULL AND m.title ILIKE sqlc.arg(title_like)::text
       AND m.starts_at >= sqlc.arg(since)::timestamptz AND m.starts_at <= sqlc.arg(before)::timestamptz
       AND (m.starts_at, 1, m.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_src)::int, sqlc.arg(before_id)::bigint)
       AND (m.ended_at IS NOT NULL OR m.ends_at <= sqlc.arg(now)::timestamptz)
       AND (m.ended_at IS NULL OR m.ended_at > m.starts_at OR (SELECT t.id FROM talk_meeting_times t WHERE t.meeting_id = m.id LIMIT 1) IS NOT NULL)
       AND NOT EXISTS (SELECT 1 FROM talk_calls c WHERE c.room_id = m.room_id AND c.ended_at IS NULL AND c.people <> '{}')
     ORDER BY m.starts_at DESC, m.id DESC LIMIT sqlc.arg(n)::int)
    UNION ALL
    (SELECT 1, m.id, m.starts_at FROM talk_meetings m
     WHERE m.invitees @> ARRAY[sqlc.arg(user_id)::bigint] AND m.owner_id <> sqlc.arg(user_id)::bigint
       AND NOT m.repeats AND m.ends_at IS NOT NULL AND m.title ILIKE sqlc.arg(title_like)::text
       AND m.id NOT IN (SELECT r.meeting_id FROM meetings_removed r WHERE r.user_id = sqlc.arg(user_id)::bigint AND r.meeting_id IS NOT NULL)
       AND m.starts_at >= sqlc.arg(since)::timestamptz
       AND (m.starts_at, 1, m.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_src)::int, sqlc.arg(before_id)::bigint)
       AND (m.ended_at IS NOT NULL OR m.ends_at <= sqlc.arg(now)::timestamptz)
       AND (m.ended_at IS NULL OR m.ended_at > m.starts_at OR (SELECT t.id FROM talk_meeting_times t WHERE t.meeting_id = m.id LIMIT 1) IS NOT NULL)
       AND NOT EXISTS (SELECT 1 FROM talk_calls c WHERE c.room_id = m.room_id AND c.ended_at IS NULL AND c.people <> '{}')
     ORDER BY m.starts_at DESC, m.id DESC LIMIT sqlc.arg(n)::int)
    UNION ALL
    -- A time of a series still going on is not over: its people are in the call.
    (SELECT 2, t.id, t.held_at FROM (
         SELECT o.id, o.room_id FROM talk_meetings o WHERE o.owner_id = sqlc.arg(user_id)::bigint AND o.repeats AND o.title ILIKE sqlc.arg(title_like)::text
         UNION
         SELECT i.id, i.room_id FROM talk_meetings i WHERE i.invitees @> ARRAY[sqlc.arg(user_id)::bigint] AND i.repeats AND i.title ILIKE sqlc.arg(title_like)::text
           AND i.id NOT IN (SELECT r.meeting_id FROM meetings_removed r WHERE r.user_id = sqlc.arg(user_id)::bigint AND r.meeting_id IS NOT NULL)
     ) m JOIN talk_meeting_times t ON t.meeting_id = m.id
     WHERE t.held_at >= sqlc.arg(since)::timestamptz
       AND t.id NOT IN (SELECT r.time_id FROM meetings_removed r WHERE r.user_id = sqlc.arg(user_id)::bigint AND r.time_id IS NOT NULL)
       AND (t.held_at, 2, t.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_src)::int, sqlc.arg(before_id)::bigint)
       AND NOT (EXISTS (SELECT 1 FROM talk_calls c WHERE c.room_id = m.room_id AND c.ended_at IS NULL AND c.people <> '{}')
           AND NOT EXISTS (SELECT 1 FROM talk_meeting_times later WHERE later.meeting_id = m.id AND later.held_at > t.held_at))
     ORDER BY t.held_at DESC, t.id DESC LIMIT sqlc.arg(n)::int)
    UNION ALL
    (SELECT 3, b.id, b.starts_at FROM appt_bookings b
     WHERE b.owner_id = sqlc.arg(user_id)::bigint AND b.status = 'booked' AND b.meeting IS NULL AND b.booked_link <> '' AND b.title ILIKE sqlc.arg(title_like)::text
       AND b.starts_at >= sqlc.arg(since)::timestamptz AND b.starts_at <= sqlc.arg(before)::timestamptz AND b.starts_at <= sqlc.arg(now)::timestamptz
       AND (b.starts_at, 3, b.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_src)::int, sqlc.arg(before_id)::bigint)
       AND b.ends_at <= sqlc.arg(now)::timestamptz
     ORDER BY b.starts_at DESC, b.id DESC LIMIT sqlc.arg(n)::int)
    UNION ALL
    (SELECT 4, o.id, o.first_start + interval '14 hours' FROM pim_collections p JOIN pim_objects o ON o.collection_id = p.id
     WHERE p.owner_id = sqlc.arg(user_id)::bigint AND p.kind = 'calendar' AND o.component = 'VEVENT' AND o.title ILIKE sqlc.arg(title_like)::text
       AND o.first_start >= sqlc.arg(since)::timestamptz - interval '14 hours' AND o.first_start <= sqlc.arg(before)::timestamptz - interval '14 hours'
       AND o.first_start <= sqlc.arg(now)::timestamptz - interval '14 hours'
       AND (o.first_start + interval '14 hours', 4, o.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_src)::int, sqlc.arg(before_id)::bigint)
       AND o.last_end <= sqlc.arg(now)::timestamptz + interval '14 hours' AND o.last_end < o.first_start + interval '3 days'
       AND NOT starts_with(o.uid, 'appt-')
       AND o.id NOT IN (SELECT r.object_id FROM meetings_removed r WHERE r.user_id = sqlc.arg(user_id)::bigint AND r.object_id IS NOT NULL)
       AND hearth_video_event(o.search_text, o.data)
       AND strpos(o.data, 'X-HEARTH-TALK-MEETING') = 0 AND strpos(o.data, 'STATUS:CANCELLED') = 0
     ORDER BY o.first_start DESC, o.id DESC LIMIT sqlc.arg(n)::int)
) seen
ORDER BY at DESC, src DESC, id DESC LIMIT sqlc.arg(n)::int;

-- What is to come or going on, soonest first, single meetings and series
-- alike (a series' next time is read from its event). Rows as MeetingsPast's.
-- A single meeting is looked for from a week back: none lasts longer.
-- name: MeetingsComing :many
SELECT seen.src::int AS src, seen.id::bigint AS id, seen.at::timestamptz AS at FROM (
    (SELECT 1 AS src, m.id, m.starts_at AS at FROM talk_meetings m
     WHERE m.owner_id = sqlc.arg(user_id)::bigint AND NOT m.interview AND m.ended_at IS NULL AND m.room_id IS NOT NULL
       AND (m.expires_at IS NULL OR m.expires_at > sqlc.arg(now)::timestamptz)
       AND (m.repeats OR (m.starts_at > sqlc.arg(now)::timestamptz - interval '7 days' AND m.ends_at IS NOT NULL
         AND (m.ends_at > sqlc.arg(now)::timestamptz OR EXISTS (SELECT 1 FROM talk_calls c WHERE c.room_id = m.room_id AND c.ended_at IS NULL AND c.people <> '{}'))))
     ORDER BY m.starts_at, m.id LIMIT 500)
    UNION ALL
    (SELECT 1, m.id, m.starts_at FROM talk_meetings m
     WHERE m.invitees @> ARRAY[sqlc.arg(user_id)::bigint] AND m.owner_id <> sqlc.arg(user_id)::bigint AND m.ended_at IS NULL AND m.room_id IS NOT NULL
       AND m.id NOT IN (SELECT r.meeting_id FROM meetings_removed r WHERE r.user_id = sqlc.arg(user_id)::bigint AND r.meeting_id IS NOT NULL)
       AND (m.expires_at IS NULL OR m.expires_at > sqlc.arg(now)::timestamptz)
       AND (m.repeats OR (m.starts_at > sqlc.arg(now)::timestamptz - interval '7 days' AND m.ends_at IS NOT NULL
         AND (m.ends_at > sqlc.arg(now)::timestamptz OR EXISTS (SELECT 1 FROM talk_calls c WHERE c.room_id = m.room_id AND c.ended_at IS NULL AND c.people <> '{}'))))
     ORDER BY m.starts_at, m.id LIMIT 500)
    UNION ALL
    (SELECT 3, b.id, b.starts_at FROM appt_bookings b
     WHERE b.owner_id = sqlc.arg(user_id)::bigint AND b.status = 'booked' AND b.meeting IS NULL AND b.booked_link <> ''
       AND b.starts_at > sqlc.arg(now)::timestamptz - interval '7 days' AND b.ends_at > sqlc.arg(now)::timestamptz
     ORDER BY b.starts_at, b.id LIMIT 500)
    UNION ALL
    (SELECT 4, o.id, o.first_start FROM pim_collections p JOIN pim_objects o ON o.collection_id = p.id
     WHERE p.owner_id = sqlc.arg(user_id)::bigint AND p.kind = 'calendar' AND o.component = 'VEVENT'
       AND o.first_start < sqlc.arg(now)::timestamptz + interval '400 days' AND (o.last_end IS NULL OR o.last_end > sqlc.arg(now)::timestamptz)
       AND NOT starts_with(o.uid, 'appt-')
       AND o.id NOT IN (SELECT r.object_id FROM meetings_removed r WHERE r.user_id = sqlc.arg(user_id)::bigint AND r.object_id IS NOT NULL)
       AND hearth_video_event(o.search_text, o.data)
       AND strpos(o.data, 'X-HEARTH-TALK-MEETING') = 0
     ORDER BY o.first_start, o.id LIMIT 500)
) seen
ORDER BY at, src, id;

-- Hearth's meetings by id, for someone who organises them or was invited
-- (nobody else's come back). The row is TalkMeetingByToken's.
-- name: MeetingsByID :many
SELECT m.*, coalesce(u.display_name, '')::text AS owner_display, coalesce(u.username, '')::text AS owner_username,
    (u.disabled_at IS NOT NULL)::boolean AS owner_disabled
FROM talk_meetings m LEFT JOIN users u ON u.id = m.owner_id
WHERE m.id = ANY(sqlc.arg(ids)::bigint[]) AND (m.owner_id = sqlc.arg(user_id)::bigint OR m.invitees @> ARRAY[sqlc.arg(user_id)::bigint]);

-- Which of these rooms have people in a call.
-- name: MeetingRoomsLive :many
SELECT room_id FROM talk_calls WHERE room_id = ANY(sqlc.arg(rooms)::bigint[]) AND ended_at IS NULL AND people <> '{}';

-- The times meetings were held, by their own id.
-- name: MeetingTimesByID :many
SELECT * FROM talk_meeting_times WHERE id = ANY(sqlc.arg(ids)::bigint[]);

-- How many came, for the organiser's own meetings: by time for a series,
-- and the single meetings' only time.
-- name: MeetingPeopleCount :many
SELECT t.id AS time_id, t.meeting_id, count(p.time_id)::int AS people
FROM talk_meetings m JOIN talk_meeting_times t ON t.meeting_id = m.id LEFT JOIN talk_meeting_people p ON p.time_id = t.id
WHERE m.id = ANY(sqlc.arg(meetings)::bigint[]) AND m.owner_id = sqlc.arg(owner_id)::bigint
  AND (NOT m.repeats OR t.id = ANY(sqlc.arg(times)::bigint[]))
GROUP BY t.id, t.meeting_id;

-- Who came to one of the organiser's meetings: a series' one time, or
-- (time_id 0) a single meeting.
-- name: MeetingPeople :many
SELECT coalesce(nullif(u.display_name, ''), u.username, p.name)::text AS name, (p.user_id IS NULL)::boolean AS guest
FROM talk_meetings m JOIN talk_meeting_times t ON t.meeting_id = m.id JOIN talk_meeting_people p ON p.time_id = t.id
LEFT JOIN users u ON u.id = p.user_id
WHERE m.id = sqlc.arg(meeting_id)::bigint AND m.owner_id = sqlc.arg(owner_id)::bigint
  AND (sqlc.arg(time_id)::bigint = 0 OR t.id = sqlc.arg(time_id)::bigint)
ORDER BY guest, lower(coalesce(nullif(u.display_name, ''), u.username, p.name)) LIMIT 1000;

-- Someone came in, or was given the way in: the meeting's row is held so
-- that two arriving together make one time. No row: not a meeting's room.
-- name: MeetingForArrival :one
SELECT id, repeats FROM talk_meetings WHERE room_id = sqlc.arg(room_id)::bigint AND ended_at IS NULL FOR NO KEY UPDATE;

-- The time they came to: a single meeting's only one, or a series' last
-- when somebody came in within the last few hours.
-- name: MeetingTimeSeen :one
UPDATE talk_meeting_times SET seen_at = now() WHERE id = (
    SELECT t.id FROM talk_meeting_times t
    WHERE t.meeting_id = sqlc.arg(meeting_id)::bigint AND (NOT sqlc.arg(repeats)::boolean OR t.seen_at > now() - interval '4 hours')
    ORDER BY t.held_at DESC LIMIT 1)
RETURNING id;

-- name: MeetingTimeAdd :one
INSERT INTO talk_meeting_times (meeting_id) VALUES ($1) RETURNING id;

-- An account that is there, or a guest of the meeting's room.
-- name: MeetingUserCame :exec
INSERT INTO talk_meeting_people (time_id, user_id)
SELECT sqlc.arg(time_id)::bigint, u.id FROM users u WHERE u.id = sqlc.arg(user_id)::bigint
ON CONFLICT DO NOTHING;

-- name: MeetingGuestCame :exec
INSERT INTO talk_meeting_people (time_id, guest_id, name)
SELECT sqlc.arg(time_id)::bigint, g.id, g.name FROM talk_guests g WHERE g.id = sqlc.arg(guest_id)::bigint AND g.room_id = sqlc.arg(room_id)::bigint
ON CONFLICT DO NOTHING;

-- The recordings of meetings: saved in the organiser's Files, or on their
-- way there.
-- name: MeetingRecordings :many
SELECT meeting_id, file_id, file_name, recorded_at, state FROM plugnmeet_recordings
WHERE meeting_id = ANY(sqlc.arg(meetings)::bigint[]) AND (state = 'waiting' OR (state = 'saved' AND file_id IS NOT NULL))
ORDER BY recorded_at, file_id LIMIT 2000;

-- Accounts by id, named, for the people invited.
-- name: MeetingInvited :many
SELECT id, coalesce(nullif(display_name, ''), username)::text AS name FROM users
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND disabled_at IS NULL ORDER BY lower(coalesce(nullif(display_name, ''), username));

-- The events of meetings (the organiser's own objects), for a series' next
-- time and for the way to them.
-- name: MeetingEvents :many
SELECT b.meeting_id, o.id, o.uid, o.data, coalesce(p.timezone, '')::text AS timezone
FROM talk_meeting_events b JOIN pim_objects o ON o.id = b.object_id JOIN pim_collections p ON p.id = o.collection_id
WHERE b.meeting_id = ANY(sqlc.arg(meetings)::bigint[]);

-- The person's own copy of an event.
-- name: MeetingOwnEvent :one
SELECT o.collection_id, o.uri FROM pim_objects o JOIN pim_collections p ON p.id = o.collection_id
WHERE o.uid = sqlc.arg(uid)::text AND p.owner_id = sqlc.arg(owner_id)::bigint AND p.kind = 'calendar' ORDER BY o.id LIMIT 1;

-- Events in the person's own calendars, by id.
-- name: MeetingOwnEvents :many
SELECT sqlc.embed(o), sqlc.embed(p) FROM pim_objects o JOIN pim_collections p ON p.id = o.collection_id
WHERE o.id = ANY(sqlc.arg(ids)::bigint[]) AND p.owner_id = sqlc.arg(owner_id)::bigint AND p.kind = 'calendar';

-- name: MeetingBookings :many
SELECT * FROM appt_bookings WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND owner_id = sqlc.arg(owner_id)::bigint;

-- The booking a meeting was made for.
-- name: MeetingBooking :one
SELECT id FROM appt_bookings WHERE owner_id = sqlc.arg(owner_id)::bigint AND event_uid = sqlc.arg(uid)::text AND meeting = sqlc.arg(token)::text;

-- Deleting a past meeting, by its organiser: one that has ended. Who came
-- goes with it; recordings stay in Files.
-- name: MeetingDelete :execrows
DELETE FROM talk_meetings WHERE id = sqlc.arg(id)::bigint AND owner_id = sqlc.arg(owner_id)::bigint AND NOT repeats
  AND ended_at IS NOT NULL;

-- One time of the organiser's series.
-- name: MeetingTimeDelete :execrows
DELETE FROM talk_meeting_times t USING talk_meetings m
WHERE t.id = sqlc.arg(id)::bigint AND m.id = t.meeting_id AND m.id = sqlc.arg(meeting_id)::bigint AND m.owner_id = sqlc.arg(owner_id)::bigint;

-- A meeting just made on the spot stays open until then: nobody has
-- joined, so no provider room is replaced (TalkMeetingUntil does that).
-- name: MeetingOpenUntil :execrows
UPDATE talk_meetings SET until_at = sqlc.arg(until_at)::timestamptz, expires_at = sqlc.arg(until_at)::timestamptz
WHERE token = sqlc.arg(token)::text AND owner_id = sqlc.arg(owner_id)::bigint AND ended_at IS NULL;

-- Taken off the person's own page: one of a meeting with all its times, one
-- time of a series, or an event.
-- name: MeetingRemove :exec
INSERT INTO meetings_removed (user_id, meeting_id, time_id, object_id)
VALUES (sqlc.arg(user_id)::bigint, sqlc.narg(meeting_id), sqlc.narg(time_id), sqlc.narg(object_id)) ON CONFLICT DO NOTHING;

-- Whether one of them, named by its key, was.
-- name: MeetingRemoved :one
SELECT EXISTS (SELECT 1 FROM meetings_removed WHERE user_id = sqlc.arg(user_id)::bigint
  AND (meeting_id = sqlc.arg(meeting_id)::bigint OR time_id = sqlc.arg(time_id)::bigint OR object_id = sqlc.arg(object_id)::bigint))::boolean;
