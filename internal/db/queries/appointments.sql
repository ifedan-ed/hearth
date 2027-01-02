-- Appointments (internal/appointments): booking pages, bookings, polls.
-- Every owner-side statement names the owner, so one person never reaches
-- another's pages, bookings or polls.

-- Booking pages ---------------------------------------------------------

-- name: ApptPages :many
SELECT * FROM appt_pages WHERE owner_id = $1 ORDER BY created_at, id;

-- name: ApptPage :one
SELECT * FROM appt_pages WHERE id = $1 AND owner_id = $2;

-- The public page: by its address.
-- name: ApptPageBySlug :one
SELECT * FROM appt_pages WHERE slug = $1;

-- name: ApptPageByID :one
SELECT * FROM appt_pages WHERE id = $1;

-- After waiting for the owner's reservation lock, the page must still
-- be the revision used to validate the answers, times and provider.
-- A simultaneous change or withdrawal takes effect on one side of the
-- reservation, never in the middle.
-- name: ApptReservePage :one
SELECT p.id FROM appt_pages p JOIN users u ON u.id = p.owner_id
WHERE p.id = sqlc.arg(id) AND p.owner_id = sqlc.arg(owner_id)
    AND p.calendar_id = sqlc.arg(calendar_id) AND p.updated_at = sqlc.arg(updated_at)
    AND p.active AND u.disabled_at IS NULL AND u.kind = 'user'
FOR SHARE OF p;

-- name: ApptCreatePage :one
INSERT INTO appt_pages (owner_id, slug, title, active, calendar_id, rules)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: ApptUpdatePage :one
UPDATE appt_pages SET slug = $3, title = $4, active = $5, calendar_id = $6, rules = $7, updated_at = now()
WHERE id = $1 AND owner_id = $2 RETURNING *;

-- name: ApptDeletePage :execrows
DELETE FROM appt_pages WHERE id = $1 AND owner_id = $2;

-- Bookings ----------------------------------------------------------------

-- Serialises bookings of one owner: whoever holds it checks the owner's
-- free time and writes, so two people booking the last slot at once
-- cannot both win. Held to the end of the transaction.
-- name: ApptLockOwner :exec
SELECT pg_advisory_xact_lock(hashtextextended('appt-owner', sqlc.arg(owner_id)::bigint));

-- The owner's bookings that hold time in [since, until): the overlap
-- check (the buffers widen the window), and the page's, for its limit per
-- day. A booking being moved (id except_id) does not stand in its own way.
-- name: ApptBookedBetween :many
SELECT id, page_id, starts_at, ends_at FROM appt_bookings
WHERE owner_id = $1 AND status = 'booked' AND id <> sqlc.arg(except_id)::bigint
  AND starts_at < sqlc.arg(until)::timestamptz AND ends_at > sqlc.arg(since)::timestamptz
ORDER BY starts_at;

-- name: ApptCreateBooking :one
INSERT INTO appt_bookings (page_id, owner_id, title, starts_at, ends_at, name, email, zone, answers, token_hash, event_uid, calendar_id, event_uri, meeting, booked_location, booked_link, plugnmeet_connection_id,
    conference_provider, conference_connection_id, bigbluebutton_connection_id, jitsi_connection_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21) RETURNING *;

-- The PIM writer already owns the calendar change lock. Take a shared
-- lock only on this reservation and verify the revision being written,
-- never a second owner's lock in reverse order.
-- name: ApptCurrentMove :one
SELECT b.id FROM appt_bookings b
WHERE b.id = @id AND b.owner_id = @owner_id AND b.status = 'booked'
  AND b.starts_at = @starts_at AND b.ends_at = @ends_at AND b.event_uid = @event_uid
  AND b.event_uri = @event_uri AND b.calendar_id = sqlc.narg(calendar_id)
  AND b.calendar_move_revision = @calendar_move_revision
FOR SHARE OF b;

-- The calendar writer holds the collection lock. Claim this exact
-- reservation and its original calendar item before writing it. A
-- failed event update rolls back the claim along with the sync token.
-- An originally missing object may only be created with If-None-Match.
-- name: ApptFinishCalendarMove :one
UPDATE appt_bookings b
SET pending_calendar_object_id = NULL, pending_calendar_start = NULL, pending_calendar_end = NULL
WHERE b.id = @id AND b.owner_id = @owner_id AND b.status = 'booked'
  AND b.starts_at = @starts_at AND b.ends_at = @ends_at AND b.event_uid = @event_uid
  AND b.event_uri = @event_uri AND b.calendar_id = sqlc.narg(calendar_id)
  AND b.calendar_move_revision = @calendar_move_revision AND b.pending_calendar_start IS NOT NULL
  AND b.pending_calendar_object_id IS NOT DISTINCT FROM (
      SELECT o.id FROM pim_objects o
      WHERE o.collection_id = b.calendar_id AND o.uri = b.event_uri AND o.uid = b.event_uid
  )
RETURNING b.id;

-- name: ApptBookingByToken :one
SELECT * FROM appt_bookings WHERE token_hash = $1;

-- name: ApptBookingByUID :one
SELECT * FROM appt_bookings WHERE event_uid = $1;

-- name: ApptBookingByID :one
SELECT * FROM appt_bookings WHERE id = $1;

-- Take the same owner lock as a public reschedule, before the calendar
-- locks. A guest copy has the same UID but a different address.
-- name: ApptRelocationOwner :one
SELECT owner_id FROM appt_bookings
WHERE event_uid = @uid::text AND calendar_id = @old_calendar::bigint AND event_uri = @old_uri::text;

-- name: ApptOwnBooking :one
SELECT * FROM appt_bookings WHERE id = $1 AND owner_id = $2;

-- The owner's bookings from a time on (upcoming), soonest first. One whose
-- meeting was ended is over, whatever its time: an ended meeting never
-- opens again.
-- name: ApptBookings :many
SELECT b.* FROM appt_bookings b
WHERE b.owner_id = $1 AND b.status = 'booked' AND b.ends_at > sqlc.arg(since)::timestamptz
  AND NOT EXISTS (SELECT 1 FROM talk_meetings m WHERE m.token = b.meeting AND m.ended_at IS NOT NULL)
ORDER BY b.starts_at LIMIT 500;

-- Whose booking pages and bookings a calendar holds: with a shared
-- calendar, not its owner's alone.
-- name: ApptCalendarOwners :many
SELECT owner_id FROM appt_pages WHERE calendar_id = sqlc.arg(calendar_id)::bigint
UNION SELECT owner_id FROM appt_bookings WHERE calendar_id = sqlc.arg(calendar_id)::bigint
ORDER BY owner_id;

-- The bookings to come in a calendar, which are cancelled when it is
-- deleted. As in ApptBookings, one whose meeting was ended is over.
-- name: ApptCalendarBookings :many
SELECT b.* FROM appt_bookings b
WHERE b.calendar_id = sqlc.arg(calendar_id)::bigint AND b.status = 'booked' AND b.ends_at > sqlc.arg(since)::timestamptz
  AND NOT EXISTS (SELECT 1 FROM talk_meetings m WHERE m.token = b.meeting AND m.ended_at IS NOT NULL)
ORDER BY b.starts_at, b.id;

-- The owner's bookings that are over, by their time or because their
-- meeting was ended before it, and the cancelled ones, newest first from
-- a cursor (the last row seen). One branch per partial index.
-- A booking that is over also started before now, which starts the scan
-- there and not at the furthest coming booking.
-- name: ApptPastBookings :many
SELECT b.* FROM appt_bookings b
JOIN (
    (SELECT o.id FROM appt_bookings o
     WHERE o.owner_id = sqlc.arg(owner_id) AND o.status = 'booked'
       AND o.starts_at < sqlc.arg(now)::timestamptz AND o.ends_at <= sqlc.arg(now)::timestamptz
       AND (o.starts_at, o.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_id)::bigint)
       AND (sqlc.arg(words)::text = '' OR position(sqlc.arg(words)::text IN lower(o.name || ' ' || o.email || ' ' || o.title)) > 0)
     ORDER BY o.starts_at DESC, o.id DESC LIMIT sqlc.arg(n)::int)
    UNION ALL
    (SELECT e.id FROM appt_bookings e
     WHERE e.owner_id = sqlc.arg(owner_id) AND e.status = 'booked' AND e.ends_at > sqlc.arg(now)::timestamptz
       AND EXISTS (SELECT 1 FROM talk_meetings m WHERE m.token = e.meeting AND m.ended_at IS NOT NULL)
       AND (e.starts_at, e.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_id)::bigint)
       AND (sqlc.arg(words)::text = '' OR position(sqlc.arg(words)::text IN lower(e.name || ' ' || e.email || ' ' || e.title)) > 0)
     ORDER BY e.starts_at DESC, e.id DESC LIMIT sqlc.arg(n)::int)
    UNION ALL
    (SELECT c.id FROM appt_bookings c
     WHERE c.owner_id = sqlc.arg(owner_id) AND c.status = 'cancelled'
       AND (c.starts_at, c.id) < (sqlc.arg(before)::timestamptz, sqlc.arg(before_id)::bigint)
       AND (sqlc.arg(words)::text = '' OR position(sqlc.arg(words)::text IN lower(c.name || ' ' || c.email || ' ' || c.title)) > 0)
     ORDER BY c.starts_at DESC, c.id DESC LIMIT sqlc.arg(n)::int)
) seen ON seen.id = b.id
ORDER BY b.starts_at DESC, b.id DESC LIMIT sqlc.arg(n)::int;

-- Deletes one of the owner's past bookings (as ApptPastBookings has them),
-- or with id 0 all of them: the visitor's name, address and answers go
-- with the row.
-- name: ApptDeletePast :many
DELETE FROM appt_bookings b
WHERE b.owner_id = sqlc.arg(owner_id) AND (sqlc.arg(id)::bigint = 0 OR b.id = sqlc.arg(id)::bigint)
  AND (b.status = 'cancelled' OR b.ends_at <= sqlc.arg(now)::timestamptz
       OR EXISTS (SELECT 1 FROM talk_meetings m WHERE m.token = b.meeting AND m.ended_at IS NOT NULL))
RETURNING b.*;

-- A page about to be deleted leaves its place and link with the bookings
-- made before each booking kept its own.
-- name: ApptKeepPlace :exec
UPDATE appt_bookings SET booked_location = coalesce(booked_location, sqlc.arg(location)::text),
    booked_link = coalesce(booked_link, sqlc.arg(link)::text)
WHERE page_id = sqlc.arg(page_id)::bigint AND owner_id = sqlc.arg(owner_id)
  AND (booked_location IS NULL OR booked_link IS NULL);

-- A public reschedule must retain the first uncommitted source slot.
-- The reservation is authoritative. Never adopt a divergent time read
-- from a calendar client whose scheduling hook may still be running.
-- name: ApptReserveMove :one
UPDATE appt_bookings b SET starts_at = @starts_at, ends_at = @ends_at,
    calendar_move_revision = b.calendar_move_revision + 1,
    pending_calendar_start = coalesce(b.pending_calendar_start, b.starts_at),
    pending_calendar_end = coalesce(b.pending_calendar_end, b.ends_at),
    pending_calendar_object_id = CASE WHEN b.pending_calendar_start IS NULL THEN (
        SELECT o.id FROM pim_objects o
        WHERE o.collection_id = b.calendar_id AND o.uri = b.event_uri AND o.uid = b.event_uid
    ) ELSE b.pending_calendar_object_id END
WHERE b.id = @id AND b.status = 'booked' RETURNING b.*;

-- A calendar edit itself selected the new time. Outstanding public
-- move repairs have no more work to do.
-- name: ApptMoveBooking :one
UPDATE appt_bookings SET starts_at = $2, ends_at = $3,
    calendar_move_revision = calendar_move_revision + 1,
    pending_calendar_object_id = NULL, pending_calendar_start = NULL, pending_calendar_end = NULL
WHERE id = $1 AND status = 'booked' RETURNING *;

-- A MOVE relocates the booking in the same transaction as the event.
-- The old calendar and URI distinguish the original from an imported
-- copy with the same UID. Check the returned slot before committing.
-- name: ApptRelocateBooking :one
UPDATE appt_bookings b SET calendar_id = @new_calendar::bigint, event_uri = @new_uri::text
WHERE b.event_uid = @uid::text AND b.owner_id = @owner_id AND b.calendar_id = @old_calendar::bigint AND b.event_uri = @old_uri::text
  AND (b.status = 'booked' OR b.cancelled_at >= @source_modified::timestamptz)
RETURNING b.status, b.starts_at, b.ends_at;

-- A client may lose the response to a successful calendar commit.
-- A booking with its event present must survive that error.
-- name: ApptDropUnwrittenBooking :execrows
DELETE FROM appt_bookings b
WHERE b.id = $1 AND b.owner_id = $2 AND b.status = 'booked' AND NOT EXISTS (
    SELECT 1 FROM pim_objects o
    WHERE o.collection_id = b.calendar_id AND o.uri = b.event_uri AND o.uid = b.event_uid
);

-- name: ApptCancelBooking :one
UPDATE appt_bookings SET status = 'cancelled', cancelled_at = now(),
    pending_calendar_object_id = NULL, pending_calendar_start = NULL, pending_calendar_end = NULL
WHERE id = $1 AND status = 'booked' RETURNING *;

-- The booker's address was refused for good; no row when that was known.
-- name: ApptMailRefused :one
UPDATE appt_bookings SET mail_refused = true WHERE id = $1 AND NOT mail_refused RETURNING *;

-- Polls --------------------------------------------------------------------

-- name: ApptPolls :many
SELECT p.*, (SELECT count(*) FROM appt_poll_votes v WHERE v.poll_id = p.id)::int AS votes
FROM appt_polls p WHERE p.owner_id = $1 ORDER BY p.created_at DESC, p.id DESC;

-- name: ApptPoll :one
SELECT * FROM appt_polls WHERE id = $1 AND owner_id = $2;

-- name: ApptPollByToken :one
SELECT * FROM appt_polls WHERE token = $1;

-- name: ApptCreatePoll :one
INSERT INTO appt_polls (owner_id, token, title, description, location, zone, calendar_id)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: ApptUpdatePoll :one
UPDATE appt_polls SET title = $3, description = $4, location = $5, zone = $6, calendar_id = $7, updated_at = clock_timestamp()
WHERE id = $1 AND owner_id = $2 AND closed_at IS NULL RETURNING *;

-- Schedule uses the poll and answers it read to prepare the calendar
-- invitation. Claim that same revision inside the event's transaction.
-- name: ApptClosePoll :one
UPDATE appt_polls SET chosen_option = $2, event_uid = $3, closed_at = now(), updated_at = now()
WHERE id = $1 AND owner_id = $4 AND closed_at IS NULL AND updated_at = $5 RETURNING *;

-- name: ApptDeletePoll :execrows
DELETE FROM appt_polls WHERE id = $1 AND owner_id = $2;

-- name: ApptPollOptions :many
SELECT * FROM appt_poll_options WHERE poll_id = $1 ORDER BY starts_at, ends_at;

-- name: ApptAddPollOption :exec
INSERT INTO appt_poll_options (poll_id, starts_at, ends_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: ApptDeletePollOption :exec
DELETE FROM appt_poll_options WHERE id = $1 AND poll_id = $2;

-- name: ApptPollVotes :many
SELECT * FROM appt_poll_votes WHERE poll_id = $1 ORDER BY id;

-- name: ApptPollVoteByToken :one
SELECT * FROM appt_poll_votes WHERE token_hash = $1 AND poll_id = $2;

-- A vote changes the poll revision in the same statement. A concurrent
-- Schedule either sees the change or closes first and refuses the vote.
-- name: ApptCreateVote :one
WITH accepting AS (
    UPDATE appt_polls SET updated_at = clock_timestamp()
    WHERE id = sqlc.arg(poll_id)::bigint AND closed_at IS NULL RETURNING id
)
INSERT INTO appt_poll_votes (poll_id, name, email, answers, token_hash)
SELECT id, sqlc.arg(name)::text, sqlc.arg(email)::text, sqlc.arg(answers)::jsonb, sqlc.arg(token_hash)::bytea
FROM accepting RETURNING *;

-- name: ApptUpdateVote :one
WITH accepting AS (
    UPDATE appt_polls SET updated_at = clock_timestamp()
    WHERE id = sqlc.arg(poll_id)::bigint AND closed_at IS NULL RETURNING id
)
UPDATE appt_poll_votes AS v SET name = sqlc.arg(name), email = sqlc.arg(email), answers = sqlc.arg(answers), updated_at = now()
WHERE v.id = sqlc.arg(id) AND v.poll_id IN (SELECT accepting.id FROM accepting) RETURNING v.*;

-- name: ApptDeleteVote :execrows
WITH owned AS (
    UPDATE appt_polls SET updated_at = clock_timestamp()
    WHERE id = sqlc.arg(poll_id)::bigint AND owner_id = sqlc.arg(owner_id) RETURNING id
)
DELETE FROM appt_poll_votes AS v WHERE v.id = sqlc.arg(id) AND v.poll_id IN (SELECT owned.id FROM owned);
