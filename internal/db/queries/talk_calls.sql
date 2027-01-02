-- Talk's calls (internal/talk calls.go).

-- The notice a call's key travels in: its sender, kind and reference, so
-- the server checks it is the caller's own line about a call in this room
-- without reading it.
-- name: TalkCallNotice :one
SELECT sender_id, kind, ref FROM talk_messages WHERE room_id = $1 AND seq = $2;

-- A call that never got anyone in (the starter's connection failed) is
-- over after a minute, before another starts.
-- name: TalkEndStaleCall :exec
UPDATE talk_calls SET ended_at = now()
WHERE room_id = $1 AND ended_at IS NULL AND people = '{}' AND started_at < now() - interval '1 minute';

-- Starting: nothing when a call is already going on in the room (the
-- partial unique index), and the caller joins that one instead.
-- name: TalkStartCall :one
INSERT INTO talk_calls (room_id, start_seq, key_seq, started_by, video)
VALUES (@room_id, @start_seq, @start_seq, @started_by, @video)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: TalkLiveCall :one
SELECT * FROM talk_calls WHERE room_id = $1 AND ended_at IS NULL;

-- A meeting with no media yet: serialize ticket issue
-- and cancellation with the first participant joining.
-- name: TalkLiveCallForUpdate :one
SELECT * FROM talk_calls WHERE room_id = $1 AND ended_at IS NULL FOR UPDATE;

-- name: TalkCallByID :one
SELECT * FROM talk_calls WHERE id = $1 AND room_id = $2;

-- The calls going on in the person's rooms, for the room list: one
-- statement whatever the number of rooms (the live index per room).
-- name: TalkLiveCallsOf :many
SELECT c.* FROM talk_members m JOIN talk_calls c ON c.room_id = m.room_id AND c.ended_at IS NULL
WHERE m.user_id = $1;

-- The calls a page of the chat names by their start notices (the history
-- lines).
-- name: TalkCallsAt :many
SELECT * FROM talk_calls WHERE room_id = @room_id AND start_seq = ANY(@seqs::bigint[]);

-- A new key for the call, never an older one.
-- name: TalkCallKey :one
UPDATE talk_calls SET key_seq = @key_seq
WHERE id = @id AND ended_at IS NULL AND key_seq < @key_seq
RETURNING *;

-- LiveKit says someone came in: in the call now, and among those who were.
-- Answered once someone other than the caller is in.
-- name: TalkCallJoined :one
UPDATE talk_calls SET
    people = CASE WHEN @user_id::bigint = ANY(people) THEN people ELSE array_append(people, @user_id::bigint) END,
    joined = CASE WHEN @user_id::bigint = ANY(joined) THEN joined ELSE array_append(joined, @user_id::bigint) END,
    answered_at = CASE WHEN answered_at IS NULL AND started_by IS DISTINCT FROM @user_id::bigint THEN now() ELSE answered_at END
WHERE id = @id AND ended_at IS NULL
RETURNING *;

-- Someone left the call: out of it, and the call is over once nobody is
-- left in it. hung_up: they pressed Hang up (not LiveKit noticing them
-- gone), which in a direct chat ends the call for both, as a phone call.
-- Read people and ended_at from the target row itself. PostgreSQL
-- rechecks it after waiting for a simultaneous join, leave or end.
-- Before anyone connects to a meeting, only the last accepted ticket
-- can end that call. A media webhook carries the pre-request revision.
-- An explicit hang-up has no remote lookup and passes an empty one.
-- name: TalkCallLeft :one
UPDATE talk_calls c SET
    people = CASE WHEN @hung_up::boolean AND r.kind = 'direct' THEN '{}'
                  ELSE array_remove(c.people, @user_id::bigint) END,
    ended_at = CASE WHEN (@hung_up::boolean AND r.kind = 'direct')
                     OR (cardinality(array_remove(c.people, @user_id::bigint)) = 0 AND
                         (cardinality(c.people) > 0 OR
                          (r.kind <> 'meeting' AND (c.started_by = @user_id::bigint OR c.started_by IS NULL))))
                     THEN now() END
FROM talk_rooms r
WHERE c.id = @id AND c.ended_at IS NULL AND r.id = c.room_id
    AND (@known::text = '' OR (c.xmin::text = @known::text AND
        NOT EXISTS (SELECT FROM talk_breakouts b WHERE b.call_id = c.id)))
RETURNING c.*;

-- The call is over: LiveKit closed its room, the one called in a direct
-- chat said no, or the sweep found nobody in it.
-- name: TalkCallEnded :one
UPDATE talk_calls SET ended_at = now(), people = '{}'
WHERE id = $1 AND ended_at IS NULL
RETURNING *;

-- The calls the sweep asks LiveKit about: going on for a while.
-- name: TalkCallsToCheck :many
SELECT id, people, xmin::text AS revision FROM talk_calls
WHERE ended_at IS NULL AND host_call IS NULL AND started_at < now() - interval '1 minute' ORDER BY id LIMIT 500;

-- Remember the row version across the LiveKit requests only. A device
-- switch writes a new row even when the same names remain on the call.
-- name: TalkCallSnapshot :one
SELECT c.xmin::text AS revision, coalesce(b.rooms, 0)::int AS rooms
FROM talk_calls c LEFT JOIN talk_breakouts b ON b.call_id = c.id
WHERE c.id = $1 AND c.ended_at IS NULL;

-- Only the room whose absence we confirmed in LiveKit may be closed.
-- A call split into other rooms while we asked is still in progress.
-- name: TalkCallRoomFinished :one
UPDATE talk_calls c SET ended_at = now(), people = '{}'
WHERE c.id = @id AND c.ended_at IS NULL AND c.xmin::text = @known::text
    AND NOT EXISTS (SELECT FROM talk_breakouts b WHERE b.call_id = c.id)
RETURNING c.*;

-- Who LiveKit says is in the call, when a webhook was lost. A webhook
-- or hang-up during the network round trip takes precedence, including
-- when the older snapshot would end the call.
-- name: TalkCallPeople :one
UPDATE talk_calls SET people = @people::bigint[],
    ended_at = CASE WHEN cardinality(@people::bigint[]) = 0 THEN now() END
WHERE id = @id AND ended_at IS NULL AND xmin::text = @known::text
RETURNING *;

-- Direct calls nobody answered within the ring's time (talk.RingTimeout):
-- over, whatever the caller's device did. Ended here, so they ring on
-- nowhere. So are those of another server that said nothing of them for an
-- hour.
-- name: TalkCallsUnanswered :many
UPDATE talk_calls c SET ended_at = now(), people = '{}'
FROM talk_rooms r
WHERE r.id = c.room_id AND c.ended_at IS NULL
    AND (r.kind = 'direct' AND c.answered_at IS NULL AND c.started_at < now() - make_interval(secs => @ring::float8)
         OR c.host_call IS NOT NULL AND c.told_at < now() - interval '1 hour')
RETURNING c.*;

-- The calls LiveKit here carries that someone is in.
-- name: TalkCallsWith :many
SELECT id FROM talk_calls WHERE ended_at IS NULL AND host_call IS NULL AND @user_id::bigint = ANY(people);

-- Calls in chats between servers (farcalls.go). A call as it is now, with
-- the time it was read, which orders what other servers are told.
-- name: TalkCallNow :one
SELECT sqlc.embed(c), clock_timestamp()::timestamptz AS at FROM talk_calls c WHERE c.id = $1 AND c.room_id = $2;

-- The copy of a call another server carries, by its number there.
-- name: TalkCallThere :one
SELECT * FROM talk_calls WHERE room_id = @room_id AND host_call = @host_call::bigint;

-- name: TalkCallStartedAt :one
SELECT * FROM talk_calls WHERE room_id = $1 AND start_seq = $2;

-- name: TalkCopyCall :one
INSERT INTO talk_calls (room_id, start_seq, key_seq, started_by, video, started_at, answered_at, ended_at, people, joined, host_call, told_at)
VALUES (@room_id, @start_seq, @key_seq, @started_by, @video, @started_at, @answered_at, @ended_at, @people, @joined, @host_call::bigint, @told_at)
RETURNING *;

-- What was heard of it since. When it started and was answered stay as
-- first told.
-- name: TalkCallTold :one
UPDATE talk_calls SET key_seq = greatest(key_seq, @key_seq), answered_at = coalesce(answered_at, @answered_at), ended_at = @ended_at,
    people = @people, joined = @joined, told_at = @told_at
WHERE id = @id AND ended_at IS NULL AND told_at < @told_at
RETURNING *;

-- The copies still going on after a while, with somebody here in the chat
-- to ask the host for.
-- name: TalkCallCopies :many
SELECT DISTINCT ON (c.id) c.id, c.room_id, c.host_call::bigint AS host_call, m.user_id
FROM talk_calls c JOIN talk_members m ON m.room_id = c.room_id JOIN users u ON u.id = m.user_id AND u.kind <> 'remote'
WHERE c.ended_at IS NULL AND c.host_call IS NOT NULL AND c.started_at < now() - interval '1 minute' ORDER BY c.id LIMIT 500;

-- name: TalkSetCallsURL :exec
UPDATE talk_rooms SET calls_url = @calls_url WHERE id = @id AND host <> '';

-- Where the calls of the person's chats with other servers are carried:
-- the chats they are in now, a direct one only while both want it.
-- name: TalkCallServers :many
SELECT DISTINCT r.calls_url FROM talk_members m JOIN talk_rooms r ON r.id = m.room_id
LEFT JOIN talk_members o ON r.kind = 'direct' AND o.room_id = r.id AND o.user_id <> m.user_id
LEFT JOIN talk_contacts c ON c.user_id = m.user_id AND c.far_id = o.user_id
WHERE m.user_id = $1 AND r.host <> '' AND r.calls_url <> '' AND (r.kind = 'group' OR c.state = 'accepted') ORDER BY 1 LIMIT 50;
