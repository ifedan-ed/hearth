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

-- In a chat whose messages expire, a file whose message does not name it
-- (TalkFilesWith) goes a day after such a message sent now would.
-- name: TalkPutAttachment :one
INSERT INTO talk_attachments (room_id, uploader_id, data, host_id, expires_at)
SELECT @room_id, @uploader_id, @data, @host_id,
       (SELECT CASE WHEN r.expire_secs > 0 THEN now() + make_interval(secs => r.expire_secs) + interval '1 day' END FROM talk_rooms r WHERE r.id = @room_id)
RETURNING id;

-- name: TalkAttachment :one
SELECT data, host_id FROM talk_attachments WHERE id = $1 AND room_id = $2;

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

-- A message just sent that carries media, a file or a voice message, as
-- its sender's device says (talk_media).
-- Only the sender's own written message.
-- name: TalkMarkMedia :exec
INSERT INTO talk_media (room_id, seq, kind)
SELECT m.room_id, m.seq, @kind FROM talk_messages m WHERE m.room_id = @room_id AND m.seq = @seq AND m.sender_id = @sender_id AND m.kind = 1
ON CONFLICT DO NOTHING;

-- The messages of one of the details' sections, newest first, before a
-- sequence number: one index range.
-- name: TalkMediaMessages :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.gen, m.body, m.created_at FROM talk_media d
JOIN talk_messages m ON m.room_id = d.room_id AND m.seq = d.seq
WHERE d.room_id = @room_id AND d.kind = @kind AND d.seq < @before
  AND d.seq > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0)
  AND (m.ref = 0 OR m.ref > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0))
  AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id AND g.seq IN (m.seq, m.ref))
ORDER BY d.seq DESC LIMIT @lim;
