-- Talk's Standard rooms (internal/talk standard.go, guests.go;
-- docs/plans/talk-standard.md): searching them, keeping the search's
-- words in step with edits and deletions, and their guests.

-- An edit or a deletion: the message it is about, and the edits before
-- it, leave the search (an edit's own words, if any, stand for the
-- message from now on).
-- name: TalkClearWords :exec
UPDATE talk_messages SET words = NULL
WHERE room_id = @room_id AND words IS NOT NULL AND (seq = @ref OR (kind = 2 AND ref = @ref AND seq < @seq));

-- Messages of the person's Standard rooms holding every word, newest
-- first, paged by offset (searchpage). An edit is found as the message it
-- changed (target); a reply in a thread carries its root (ref, kind 1).
-- One GIN scan of the words index, kept to the person's rooms.
-- name: TalkSearch :many
SELECT x.room_id, x.seq, x.kind, x.ref, x.sender_id, x.created_at,
       (CASE WHEN x.kind = 2 THEN x.ref ELSE x.seq END)::bigint AS target,
       r.kind AS room_kind,
       -- A direct chat has no name of its own: the other person's.
       COALESCE(NULLIF(r.name, ''), (SELECT COALESCE(NULLIF(u.display_name, ''), u.username) FROM talk_members o
           JOIN users u ON u.id = o.user_id WHERE o.room_id = r.id AND o.user_id <> @user_id LIMIT 1), '')::text AS room_name,
       ts_headline('simple', x.words, to_tsquery('simple', @query::text),
           'StartSel=<<, StopSel=>>, MaxWords=18, MinWords=6, MaxFragments=1, ShortWord=0, FragmentDelimiter=" ... "')::text AS snippet
FROM talk_members m
JOIN talk_rooms r ON r.id = m.room_id AND r.standard
JOIN talk_messages x ON x.room_id = m.room_id
WHERE m.user_id = @user_id AND x.words IS NOT NULL
  AND x.seq > m.cleared_seq AND (x.ref = 0 OR x.ref > m.cleared_seq)
  -- Nor what they removed, what refers to it, or an edit of a reply in a
  -- thread they removed.
  AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = m.user_id AND g.room_id = x.room_id AND g.seq IN (x.seq, x.ref,
      (SELECT y.ref FROM talk_messages y WHERE x.kind = 2 AND y.room_id = x.room_id AND y.seq = x.ref)))
  AND to_tsvector('simple', x.words) @@ to_tsquery('simple', @query::text)
  AND (@room_id::bigint = 0 OR x.room_id = @room_id::bigint)
ORDER BY x.created_at DESC, x.room_id, x.seq DESC
OFFSET @off LIMIT @lim;

-- The recent written messages of a Standard room, newest first, for the
-- Copilot: the chat (ref 0) and threads alike, edits as themselves; what
-- the person asking deleted with the chat, or removed, is left out.
-- name: TalkRecentPlain :many
SELECT x.seq, x.sender_id, x.kind, x.ref, x.body, x.created_at FROM talk_messages x
WHERE x.room_id = @room_id AND x.kind IN (1, 2, 3) AND x.seq <= @upto
  AND x.seq > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0)
  AND (x.ref = 0 OR x.ref > coalesce((SELECT cm.cleared_seq FROM talk_members cm WHERE cm.room_id = @room_id AND cm.user_id = @user_id), 0))
  AND NOT EXISTS (SELECT 1 FROM talk_removed g WHERE g.user_id = @user_id AND g.room_id = @room_id AND g.seq IN (x.seq, x.ref))
ORDER BY x.seq DESC LIMIT @lim;

-- One message by its place.
-- name: TalkMessageAt :one
SELECT seq, sender_id, kind, ref, body, created_at FROM talk_messages WHERE room_id = $1 AND seq = $2;

-- Names of people by id (a Standard room's senders, for the Copilot).
-- name: TalkNames :many
SELECT id, username, display_name FROM users WHERE id = ANY(@ids::bigint[]);

-- Guests by a link (guests.go).

-- A guest's pages of the chat, as TalkMessagesBefore and TalkMessagesAfter
-- page it (one range of the primary key, replies in threads left out, with
-- what is said of them), but only written messages and their edits and
-- deletions: a reaction or a notice (a call's carries its media key) is
-- never read out to a guest.
-- name: TalkGuestMessagesBefore :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.body, m.created_at, m.expires_at FROM talk_messages m
WHERE m.room_id = @room_id AND m.seq < @seq AND m.kind IN (1, 2, 3) AND NOT (m.kind = 1 AND m.ref > 0)
  AND NOT EXISTS (SELECT 1 FROM talk_messages o WHERE o.room_id = m.room_id AND o.seq = m.ref AND o.kind = 1 AND o.ref > 0) ORDER BY m.seq DESC LIMIT @lim;

-- name: TalkGuestMessagesAfter :many
SELECT m.seq, m.sender_id, m.kind, m.ref, m.body, m.created_at, m.expires_at FROM talk_messages m
WHERE m.room_id = @room_id AND m.seq > @seq AND m.kind IN (1, 2, 3) AND NOT (m.kind = 1 AND m.ref > 0)
  AND NOT EXISTS (SELECT 1 FROM talk_messages o WHERE o.room_id = m.room_id AND o.seq = m.ref AND o.kind = 1 AND o.ref > 0) ORDER BY m.seq LIMIT @lim;

-- name: TalkGuestAdd :one
INSERT INTO talk_guests (room_id, name, token_hash, link) VALUES ($1, $2, $3, $4) RETURNING id, created_at;

-- A guest by their token, while the room is still Standard and its link
-- the one they came by.
-- name: TalkGuestByToken :one
SELECT g.id, g.room_id, g.name, r.name AS room_name, r.description
FROM talk_guests g JOIN talk_rooms r ON r.id = g.room_id
WHERE g.token_hash = $1 AND r.standard AND r.link_token = g.link;

-- name: TalkGuestSeen :exec
UPDATE talk_guests SET seen_at = now() WHERE id = $1 AND seen_at < now() - interval '1 minute';

-- A room's guests, for its details and its senders' names.
-- name: TalkGuests :many
SELECT id, name FROM talk_guests WHERE room_id = $1 ORDER BY id LIMIT $2;

-- name: TalkGuestNames :many
SELECT id, name FROM talk_guests WHERE id = ANY(@ids::bigint[]);

-- name: TalkRemoveGuest :execrows
DELETE FROM talk_guests WHERE room_id = $1 AND id = $2;

-- Guests nobody has seen for a month go (their messages stay, named).
-- name: TalkGuestsGone :execrows
DELETE FROM talk_guests WHERE seen_at < now() - interval '30 days';
