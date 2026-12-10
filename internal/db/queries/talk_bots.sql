-- Talk's bots (internal/talkbots): webhooks, outgoing bots and the rooms
-- they are in. The bots table is small (an organisation's handful), so
-- the admin's lists read it whole.

-- name: TalkBotCreate :one
INSERT INTO talk_bots (kind, name, room_id, token_hash, url, secret_sealed, allow_private, any_room, per_minute, created_by)
VALUES (@kind, @name, @room_id, @token_hash, @url, @secret_sealed, @allow_private, @any_room, @per_minute, @created_by)
RETURNING id, created_at;

-- The sealed secret is set after the row, since its context is the
-- bot's id.
-- name: TalkBotSetSecret :exec
UPDATE talk_bots SET secret_sealed = @secret_sealed WHERE id = @id AND kind = 'outgoing';

-- name: TalkBotSetToken :exec
UPDATE talk_bots SET token_hash = @token_hash WHERE id = @id AND kind = 'webhook';

-- name: TalkBot :one
SELECT * FROM talk_bots WHERE id = $1;

-- Every bot, for Administration, Talk: a webhook with its room's name.
-- name: TalkBots :many
SELECT b.id, b.kind, b.name, b.enabled, b.room_id, coalesce(r.name, '')::text AS room_name, b.url,
       b.allow_private, b.any_room, b.per_minute, b.created_at, coalesce(u.username, '')::text AS created_by_name
FROM talk_bots b
LEFT JOIN talk_rooms r ON r.id = b.room_id
LEFT JOIN users u ON u.id = b.created_by
ORDER BY lower(b.name), b.id;

-- The rooms outgoing bots are in, with the rooms' names.
-- name: TalkBotRoomsOf :many
SELECT br.bot_id, br.room_id, r.name
FROM talk_bot_rooms br JOIN talk_rooms r ON r.id = br.room_id
WHERE br.bot_id = ANY(@ids::bigint[])
ORDER BY lower(r.name), r.id;

-- name: TalkBotUpdate :exec
UPDATE talk_bots SET name = @name, enabled = @enabled, url = @url, allow_private = @allow_private,
    any_room = @any_room, per_minute = @per_minute
WHERE id = @id;

-- name: TalkBotDelete :execrows
DELETE FROM talk_bots WHERE id = $1;

-- A webhook by its token, while it is on.
-- name: TalkBotByToken :one
SELECT id, name, room_id, per_minute FROM talk_bots
WHERE token_hash = $1 AND kind = 'webhook' AND enabled;

-- name: TalkBotRoomAdd :exec
INSERT INTO talk_bot_rooms (bot_id, room_id, added_by) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: TalkBotRoomRemove :execrows
DELETE FROM talk_bot_rooms WHERE bot_id = $1 AND room_id = $2;

-- The admin's choice of rooms replaces the rooms not chosen.
-- name: TalkBotRoomsKeep :exec
DELETE FROM talk_bot_rooms WHERE bot_id = @bot_id AND NOT (room_id = ANY(@keep::bigint[]));

-- How many of these rooms are Standard: the rooms an admin chooses must
-- all be.
-- name: TalkStandardCount :one
SELECT count(*) FROM talk_rooms WHERE id = ANY(@ids::bigint[]) AND standard;

-- Every outgoing bot that is on, with each room it is in: the delivery
-- table each process keeps for a few seconds (internal/talkbots).
-- name: TalkBotPairs :many
SELECT br.bot_id, br.room_id FROM talk_bot_rooms br
JOIN talk_bots b ON b.id = br.bot_id AND b.kind = 'outgoing' AND b.enabled;

-- An outgoing bot about to be sent a message of a room, while it is on
-- and still in that room.
-- name: TalkBotDelivery :one
SELECT b.id, b.name, b.url, b.secret_sealed, b.allow_private, b.per_minute
FROM talk_bots b JOIN talk_bot_rooms br ON br.bot_id = b.id AND br.room_id = @room_id
WHERE b.id = @id AND b.kind = 'outgoing' AND b.enabled;

-- What a room's details show of bots: its webhooks, the outgoing bots in
-- it, and those on that its owner may add.
-- name: TalkRoomBots :many
SELECT b.id, b.kind, b.name, b.enabled, b.any_room, (br.room_id IS NOT NULL)::bool AS in_room, b.created_at
FROM talk_bots b
LEFT JOIN talk_bot_rooms br ON br.bot_id = b.id AND br.room_id = @room_id
WHERE (b.kind = 'webhook' AND b.room_id = @room_id)
   OR (b.kind = 'outgoing' AND (br.room_id IS NOT NULL OR (b.any_room AND b.enabled)))
ORDER BY b.kind DESC, lower(b.name), b.id;

-- Standard groups by name, for an admin choosing a bot's rooms (with
-- words, and without).
-- name: TalkStandardRoomsNamed :many
SELECT id, name, members FROM talk_rooms
WHERE standard AND kind = 'group' AND name ILIKE '%' || @q::text || '%'
ORDER BY lower(name), id LIMIT @lim;

-- name: TalkStandardRooms :many
SELECT id, name, members FROM talk_rooms
WHERE standard AND kind = 'group'
ORDER BY last_at DESC, id LIMIT @lim;
