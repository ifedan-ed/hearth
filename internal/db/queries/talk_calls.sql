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

-- name: TalkCallLeft :one
UPDATE talk_calls SET people = array_remove(people, @user_id::bigint)
WHERE id = @id AND ended_at IS NULL
RETURNING *;

-- LiveKit closed the room (everyone left).
-- name: TalkCallEnded :one
UPDATE talk_calls SET ended_at = now(), people = '{}'
WHERE id = $1 AND ended_at IS NULL
RETURNING *;
