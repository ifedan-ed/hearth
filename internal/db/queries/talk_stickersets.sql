-- Sticker packs brought in from Telegram (internal/talk stickersets.go).

-- A set by Telegram's name, made when it is first asked for. The row is
-- returned either way; `made` tells the caller to start the import.
-- name: TalkStickerSetEnsure :one
INSERT INTO talk_sticker_sets (name, added_by) VALUES ($1, $2)
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING id, state, (xmax = 0)::boolean AS made;

-- name: TalkStickerSetByID :one
SELECT id, name, state FROM talk_sticker_sets WHERE id = $1;

-- name: TalkStickerSetByName :one
SELECT id, state FROM talk_sticker_sets WHERE name = $1;

-- A failed set is tried again: back to fetching, when it is failed.
-- name: TalkStickerSetRetry :execrows
UPDATE talk_sticker_sets SET state = 'fetching', error = '' WHERE id = $1 AND state = 'failed';

-- What Telegram said of the set, kept as the import starts.
-- name: TalkStickerSetDescribe :exec
UPDATE talk_sticker_sets SET title = $2, total = $3 WHERE id = $1;

-- name: TalkStickerSetDone :exec
UPDATE talk_sticker_sets SET state = $2, error = $3 WHERE id = $1;

-- The places of a set already kept, so an import taken up again fetches
-- only what is missing.
-- name: TalkSetStickerPlaces :many
SELECT pos FROM talk_set_stickers WHERE set_id = $1;

-- name: TalkSetStickerPut :exec
INSERT INTO talk_set_stickers (set_id, pos, emoji, width, height, animated, data, thumb)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (set_id, pos) DO NOTHING;

-- A sticker's picture; any signed-in person may ask (a chat shows the
-- stickers of packs its reader never added).
-- name: TalkSetStickerData :one
SELECT data FROM talk_set_stickers WHERE id = $1;

-- name: TalkSetStickerThumb :one
SELECT thumb FROM talk_set_stickers WHERE id = $1;

-- Add a set to a person's picker, after their others. Adding one they
-- have changes nothing.
-- name: TalkStickerInstall :exec
INSERT INTO talk_sticker_installs (user_id, set_id, pos)
VALUES ($1, $2, (SELECT coalesce(max(pos), 0) + 1 FROM talk_sticker_installs WHERE user_id = $1))
ON CONFLICT (user_id, set_id) DO NOTHING;

-- name: TalkStickerUninstall :execrows
DELETE FROM talk_sticker_installs WHERE user_id = $1 AND set_id = $2;

-- A person's picker: the sets they added, in their order, then the sets
-- an admin added for everyone that are ready and that the person has not
-- hidden, oldest first. Each with how many of its stickers are kept so
-- far (the picker's "12 of 120" while one is fetched).
-- name: TalkStickerPicker :many
SELECT s.id, s.name, s.title, s.state, s.error, s.total, s.for_everyone,
       (SELECT count(*) FROM talk_set_stickers k WHERE k.set_id = s.id)::integer AS kept
FROM talk_sticker_sets s
LEFT JOIN talk_sticker_installs i ON i.set_id = s.id AND i.user_id = $1
WHERE i.user_id IS NOT NULL
   OR (s.for_everyone AND s.state = 'ready'
       AND NOT EXISTS (SELECT 1 FROM talk_sticker_hidden h WHERE h.user_id = $1 AND h.set_id = s.id))
ORDER BY i.pos NULLS LAST, s.id;

-- The stickers of the sets given (a picker's), without their bytes.
-- name: TalkSetStickerItems :many
SELECT k.id, k.set_id, k.emoji, k.width, k.height, k.animated
FROM talk_set_stickers k
WHERE k.set_id = ANY(@sets::bigint[]) ORDER BY k.set_id, k.pos;

-- The packs for everyone a person hid, which they can show again.
-- name: TalkStickerHiddenSets :many
SELECT s.id, s.name, s.title
FROM talk_sticker_hidden h JOIN talk_sticker_sets s ON s.id = h.set_id
WHERE h.user_id = $1 AND s.for_everyone AND s.state = 'ready'
  AND NOT EXISTS (SELECT 1 FROM talk_sticker_installs i WHERE i.user_id = $1 AND i.set_id = s.id)
ORDER BY s.id;

-- A person hides a pack for everyone from their own picker; a pack that
-- is not for everyone is left alone (0 rows).
-- name: TalkStickerHide :execrows
INSERT INTO talk_sticker_hidden (user_id, set_id)
SELECT $1, s.id FROM talk_sticker_sets s WHERE s.id = $2 AND s.for_everyone
ON CONFLICT (user_id, set_id) DO NOTHING;

-- name: TalkStickerUnhide :exec
DELETE FROM talk_sticker_hidden WHERE user_id = $1 AND set_id = $2;

-- A person putting packs in order takes the packs for everyone among
-- them into their own (an order needs a row to keep it). One statement.
-- name: TalkStickerAdopt :exec
INSERT INTO talk_sticker_installs (user_id, set_id, pos)
SELECT @user_id, s.id, 0 FROM talk_sticker_sets s
WHERE s.id = ANY(@sets::bigint[]) AND s.for_everyone
ON CONFLICT (user_id, set_id) DO NOTHING;

-- An admin puts a pack in every picker, or takes it out of the pickers
-- of those who did not add it themselves.
-- name: TalkStickerSetEveryone :execrows
UPDATE talk_sticker_sets SET for_everyone = $2 WHERE id = $1;

-- The person's order: the sets named take the places 1, 2, ... in the
-- order given; a set not named keeps its order behind them. One statement.
-- name: TalkStickerOrder :exec
UPDATE talk_sticker_installs i
SET pos = coalesce((SELECT o.ord FROM unnest(@sets::bigint[]) WITH ORDINALITY AS o (set_id, ord) WHERE o.set_id = i.set_id LIMIT 1)::integer,
                   i.pos + cardinality(@sets::bigint[]))
WHERE i.user_id = @user_id;

-- Every set on the server for the admins: its size and how many people
-- have it.
-- name: TalkStickerSetsAdmin :many
SELECT s.id, s.name, s.title, s.state, s.error, s.total, s.for_everyone, s.created_at, coalesce(u.username, '') AS added_by,
       (SELECT count(*) FROM talk_set_stickers k WHERE k.set_id = s.id)::integer AS kept,
       (SELECT coalesce(sum(length(k.data) + length(k.thumb)), 0) FROM talk_set_stickers k WHERE k.set_id = s.id)::bigint AS bytes,
       (SELECT count(*) FROM talk_sticker_installs i WHERE i.set_id = s.id)::integer AS people
FROM talk_sticker_sets s LEFT JOIN users u ON u.id = s.added_by
ORDER BY lower(s.title), s.id;

-- An admin removes a set from the server: its stickers and everyone's
-- copy of it in their picker go with it.
-- name: TalkStickerSetDelete :execrows
DELETE FROM talk_sticker_sets WHERE id = $1;
