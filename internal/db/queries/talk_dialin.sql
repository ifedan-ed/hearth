-- Phone dial-in to Talk meetings (internal/talk dialin.go).

-- A meeting's PIN: the one it has, or the one given now (a new meeting,
-- or one made before dial-in). Nothing when the PIN given is another
-- meeting's already (the caller draws again) or the meeting has ended.
-- name: TalkMeetingPin :one
WITH had AS (SELECT h.pin FROM talk_meeting_pins h WHERE h.meeting_id = @meeting_id::bigint),
made AS (
    INSERT INTO talk_meeting_pins (meeting_id, pin)
    SELECT m.id, @pin::text FROM talk_meetings m
    WHERE m.id = @meeting_id::bigint AND m.ended_at IS NULL AND NOT EXISTS (SELECT 1 FROM had)
    ON CONFLICT DO NOTHING
    RETURNING pin
)
SELECT had.pin FROM had UNION ALL SELECT made.pin FROM made;

-- The open meeting a PIN belongs to: its room and token.
-- name: TalkMeetingByPin :one
SELECT m.id, m.token, m.room_id FROM talk_meeting_pins p JOIN talk_meetings m ON m.id = p.meeting_id
WHERE p.pin = $1 AND m.ended_at IS NULL AND m.room_id IS NOT NULL;

-- An ended meeting's PIN goes (it may be drawn again).
-- name: TalkEndMeetingPin :exec
DELETE FROM talk_meeting_pins WHERE meeting_id = $1;

-- A phone caller who gave the right PIN: the guest they knock as and the
-- room they wait in. The same number calling the same meeting again
-- replaces its earlier call.
-- name: TalkDialInAdd :exec
INSERT INTO talk_dialins (room_id, identity, guest_id, wait_room) VALUES (@room_id, @identity, @guest_id, @wait_room)
ON CONFLICT (room_id, identity) DO UPDATE SET guest_id = EXCLUDED.guest_id, wait_room = EXCLUDED.wait_room;

-- A waiting caller by the room they wait in, with their meeting's token
-- while it is open.
-- name: TalkDialInWaiting :one
SELECT d.room_id, d.guest_id, g.name, m.token FROM talk_dialins d
JOIN talk_guests g ON g.id = d.guest_id
JOIN talk_meetings m ON m.room_id = d.room_id AND m.ended_at IS NULL
WHERE d.wait_room = @wait_room AND d.identity = @identity;

-- Whether a meeting is still open.
-- name: TalkMeetingOpen :one
SELECT EXISTS (SELECT 1 FROM talk_meetings WHERE id = $1 AND ended_at IS NULL)::boolean;

-- The deployment's dial-in (Administration > Talk). Missing or empty
-- means off. An empty row stays until LiveKit has removed the trunk.
-- name: TalkDialInSettings :one
SELECT coalesce((SELECT s.numbers FROM talk_dialin_settings s), '[]'::jsonb)::jsonb AS numbers,
       coalesce((SELECT s.trunk_addresses FROM talk_dialin_settings s), '{}'::text[])::text[] AS trunk_addresses;

-- name: TalkSetDialIn :exec
INSERT INTO talk_dialin_settings (numbers, trunk_addresses) VALUES (@numbers::jsonb, @trunk_addresses::text[])
ON CONFLICT (one) DO UPDATE SET numbers = EXCLUDED.numbers, trunk_addresses = EXCLUDED.trunk_addresses, updated_at = now();

-- Turning off a deployment never configured for SIP needs no cleanup.
-- name: TalkDisableDialIn :exec
UPDATE talk_dialin_settings SET numbers = '[]', trunk_addresses = '{}', updated_at = now() WHERE one;

-- Serialize the minute job with admin changes across all processes.
-- name: TalkDialInForSync :one
SELECT numbers, trunk_addresses FROM talk_dialin_settings WHERE one FOR UPDATE;

-- name: TalkDialInCleared :exec
DELETE FROM talk_dialin_settings WHERE one AND numbers = '[]'::jsonb AND trunk_addresses = '{}'::text[];
