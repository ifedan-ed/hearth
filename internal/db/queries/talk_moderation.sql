-- A host's moderation of a Talk call (internal/talk moderation.go).

-- None: nobody moderated the call.
-- name: TalkCallRules :one
SELECT * FROM talk_call_rules WHERE call_id = $1;

-- What the others may use and whether the call is locked (null: as it was),
-- or only that something about one person changed: a new version.
-- name: TalkCallSetRules :one
INSERT INTO talk_call_rules AS r (call_id, mic, camera, screen, board, locked)
VALUES (@call_id, coalesce(sqlc.narg('mic')::boolean, true), coalesce(sqlc.narg('camera')::boolean, true), coalesce(sqlc.narg('screen')::boolean, true),
    coalesce(sqlc.narg('board')::boolean, true), coalesce(sqlc.narg('locked')::boolean, false))
ON CONFLICT (call_id) DO UPDATE SET mic = coalesce(sqlc.narg('mic')::boolean, r.mic), camera = coalesce(sqlc.narg('camera')::boolean, r.camera),
    screen = coalesce(sqlc.narg('screen')::boolean, r.screen), board = coalesce(sqlc.narg('board')::boolean, r.board),
    locked = coalesce(sqlc.narg('locked')::boolean, r.locked), version = r.version + 1
RETURNING *;

-- name: TalkCallPeopleRules :many
SELECT * FROM talk_call_people WHERE call_id = $1 ORDER BY who;

-- name: TalkCallSetPerson :exec
INSERT INTO talk_call_people AS p (call_id, who, mic, camera, screen, removed)
VALUES (@call_id, @who, coalesce(sqlc.narg('mic')::boolean, false), coalesce(sqlc.narg('camera')::boolean, false),
    coalesce(sqlc.narg('screen')::boolean, false), coalesce(sqlc.narg('removed')::boolean, false))
ON CONFLICT (call_id, who) DO UPDATE SET mic = coalesce(sqlc.narg('mic')::boolean, p.mic), camera = coalesce(sqlc.narg('camera')::boolean, p.camera),
    screen = coalesce(sqlc.narg('screen')::boolean, p.screen), removed = coalesce(sqlc.narg('removed')::boolean, p.removed);

-- Everyone may use it again: nobody is an exception any more, so turning
-- it off later turns it off for all.
-- name: TalkCallNoExceptions :exec
UPDATE talk_call_people SET mic = mic AND NOT @mic::boolean, camera = camera AND NOT @camera::boolean, screen = screen AND NOT @screen::boolean
WHERE call_id = @call_id;

-- Who hosts a call: in a chat whoever started it and the chat's owners, in
-- a meeting its organiser and the people its event invites.
-- name: TalkCallHosts :many
SELECT DISTINCT h.who::bigint AS who FROM (
    SELECT c.started_by AS who FROM talk_calls c JOIN talk_rooms r ON r.id = c.room_id
    WHERE c.id = @call_id AND r.kind <> 'meeting' AND c.started_by IS NOT NULL
    UNION ALL
    SELECT m.user_id FROM talk_calls c JOIN talk_members m ON m.room_id = c.room_id AND m.role = 'owner' WHERE c.id = @call_id
    UNION ALL
    SELECT unnest(m.invitees || m.owner_id) FROM talk_calls c JOIN talk_meetings m ON m.room_id = c.room_id WHERE c.id = @call_id) h
ORDER BY 1;
