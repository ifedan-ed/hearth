-- Talk's GIFs, stickers, attachments and xkcd (internal/talk media.go,
-- xkcd.go).

-- The row may be missing (a database emptied for tests): off then.
-- name: TalkSettings :one
SELECT coalesce((SELECT gifs FROM talk_settings), false)::boolean;

-- name: TalkSetGifs :exec
INSERT INTO talk_settings (gifs) VALUES ($1) ON CONFLICT (one) DO UPDATE SET gifs = EXCLUDED.gifs, updated_at = now();

-- name: TalkStickerPacks :many
SELECT id, name FROM talk_sticker_packs ORDER BY lower(name), id;

-- The stickers of every pack, without their bytes (the picker's list).
-- name: TalkStickerList :many
SELECT id, pack_id, name, mime, width, height FROM talk_stickers ORDER BY pack_id, id;

-- name: TalkAddPack :one
INSERT INTO talk_sticker_packs (name, created_by) VALUES ($1, $2) RETURNING id;

-- name: TalkDeletePack :execrows
DELETE FROM talk_sticker_packs WHERE id = $1;

-- name: TalkAddSticker :one
INSERT INTO talk_stickers (pack_id, name, mime, width, height, data) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id;

-- name: TalkDeleteSticker :execrows
DELETE FROM talk_stickers WHERE id = $1;

-- name: TalkSticker :one
SELECT mime, data FROM talk_stickers WHERE id = $1;

-- name: TalkPutAttachment :one
INSERT INTO talk_attachments (room_id, uploader_id, data) VALUES ($1, $2, $3) RETURNING id;

-- name: TalkAttachment :one
SELECT data FROM talk_attachments WHERE id = $1 AND room_id = $2;

-- name: XkcdLatest :one
SELECT coalesce(max(num), 0)::integer FROM xkcd_comics;

-- name: XkcdNums :many
SELECT num FROM xkcd_comics;

-- name: XkcdPut :exec
INSERT INTO xkcd_comics (num, title, alt, transcript, img, published) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (num) DO UPDATE SET title = EXCLUDED.title, alt = EXCLUDED.alt, transcript = EXCLUDED.transcript,
    img = EXCLUDED.img, published = EXCLUDED.published;

-- name: XkcdByNum :one
SELECT num, title, alt, img, published FROM xkcd_comics WHERE num = $1;

-- Words, ranked by where they are found (title first), newest first
-- among equals: one index search.
-- name: XkcdSearch :many
SELECT num, title, alt, img, published FROM xkcd_comics
WHERE words @@ websearch_to_tsquery('english', @words::text)
ORDER BY ts_rank(words, websearch_to_tsquery('english', @words::text)) DESC, num DESC LIMIT 20;
