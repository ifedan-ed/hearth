-- Breakout rooms in Talk's calls (internal/talk breakouts.go).

-- The call's breakout rooms, if it was ever split.
-- name: TalkBreakout :one
SELECT * FROM talk_breakouts WHERE call_id = $1;

-- name: TalkBreakoutSeats :many
SELECT who, room FROM talk_breakout_seats WHERE call_id = $1 ORDER BY who;

-- Opening (again): the rooms, open, the timer's end; a new version.
-- name: TalkBreakoutOpen :one
INSERT INTO talk_breakouts (call_id, rooms, open, ends_at)
VALUES (@call_id, @rooms, true, @ends_at)
ON CONFLICT (call_id) DO UPDATE SET rooms = EXCLUDED.rooms, open = true, ends_at = EXCLUDED.ends_at,
    version = talk_breakouts.version + 1, updated_at = now()
RETURNING *;

-- name: TalkBreakoutClearSeats :exec
DELETE FROM talk_breakout_seats WHERE call_id = $1;

-- name: TalkBreakoutSeat :exec
INSERT INTO talk_breakout_seats (call_id, who, room) VALUES ($1, $2, $3)
ON CONFLICT (call_id, who) DO UPDATE SET room = EXCLUDED.room;

-- A change of seats: a new version, while open.
-- name: TalkBreakoutBump :one
UPDATE talk_breakouts SET version = version + 1, updated_at = now()
WHERE call_id = $1 AND open
RETURNING *;

-- The host's timer: its end (NULL: none), while open.
-- name: TalkBreakoutTimer :one
UPDATE talk_breakouts SET ends_at = $2, version = version + 1, updated_at = now()
WHERE call_id = $1 AND open
RETURNING *;

-- Everyone back: closed; the rooms count stays, so the sweep and the
-- webhooks still look into them while people come back.
-- name: TalkBreakoutClose :one
UPDATE talk_breakouts SET open = false, ends_at = NULL, version = version + 1, updated_at = now()
WHERE call_id = $1 AND open
RETURNING *;

-- Sessions whose timer ran out: closed, for the sweep to tell.
-- name: TalkBreakoutsDue :many
UPDATE talk_breakouts SET open = false, ends_at = NULL, version = version + 1, updated_at = now()
WHERE open AND ends_at IS NOT NULL AND ends_at <= now()
RETURNING *;

-- A chat's owners: hosts of its calls with whoever started them.
-- name: TalkRoomOwners :many
SELECT user_id FROM talk_members WHERE room_id = $1 AND role = 'owner' ORDER BY user_id;
