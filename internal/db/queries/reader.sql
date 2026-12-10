-- The readers (internal/reader).

-- name: GetReaderSettings :one
SELECT * FROM reader_settings WHERE id;

-- The one row, with the table's defaults, when it is missing.
-- name: EnsureReaderSettings :exec
INSERT INTO reader_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

-- name: SetReaderSettings :one
UPDATE reader_settings SET model = $1, voice = $2, updated_at = now() WHERE id RETURNING *;

-- name: GetUserReader :one
SELECT * FROM user_reader WHERE user_id = $1;

-- name: PutUserReader :exec
INSERT INTO user_reader (user_id, model, voice, speed, theme, font_size, width, font, line_height, margins, flow, translate_to)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (user_id) DO UPDATE SET model = excluded.model, voice = excluded.voice, speed = excluded.speed,
    theme = excluded.theme, font_size = excluded.font_size, width = excluded.width, font = excluded.font,
    line_height = excluded.line_height, margins = excluded.margins, flow = excluded.flow,
    translate_to = excluded.translate_to, updated_at = now();

-- Opening a file in the reader puts it at the top of the Library; the
-- position stays as it was.
-- name: TouchReaderProgress :one
INSERT INTO reader_progress (user_id, file_id, kind, title, author) VALUES ($1, $2, $3, $4, sqlc.arg(author)::text)
ON CONFLICT (user_id, file_id) DO UPDATE SET opened_at = now(), kind = excluded.kind,
    title = CASE WHEN excluded.title = '' THEN reader_progress.title ELSE excluded.title END,
    author = CASE WHEN excluded.author = '' THEN reader_progress.author ELSE excluded.author END
RETURNING *;

-- name: SaveReaderProgress :one
UPDATE reader_progress SET position = $3, percent = $4,
    title = CASE WHEN sqlc.arg(title)::text = '' THEN title ELSE sqlc.arg(title)::text END, updated_at = now()
WHERE user_id = $1 AND file_id = $2 RETURNING *;

-- name: ListReaderProgress :many
SELECT * FROM reader_progress WHERE user_id = $1 ORDER BY opened_at DESC LIMIT $2;

-- name: DeleteReaderProgress :exec
DELETE FROM reader_progress WHERE user_id = $1 AND file_id = $2;

-- name: ListReaderMarks :many
SELECT * FROM reader_marks WHERE user_id = $1 AND file_id = $2 ORDER BY created_at, id;

-- How many marks each of a person's files has: one statement for the
-- whole Library (it was one per file).
-- name: CountReaderMarksByFile :many
SELECT file_id, count(*)::bigint AS marks FROM reader_marks WHERE user_id = $1 GROUP BY file_id;

-- name: AddReaderMark :one
INSERT INTO reader_marks (user_id, file_id, anchor, quote, note, color, style) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: UpdateReaderMark :one
UPDATE reader_marks SET note = $4, color = $5, style = $6, updated_at = now()
WHERE id = $1 AND user_id = $2 AND file_id = $3 RETURNING *;

-- The highlights hub: a person's marks in every file, newest first, a
-- page at a time (before the last one shown), narrowed to a colour and
-- to words in the quote or the note. The person's marks are few enough
-- (thousands) that the words are matched in the rows the index finds.
-- name: ListAllReaderMarks :many
SELECT m.*, coalesce(p.title, '')::text AS title, coalesce(p.kind, '')::text AS kind
FROM reader_marks m
LEFT JOIN reader_progress p ON p.user_id = m.user_id AND p.file_id = m.file_id
WHERE m.user_id = sqlc.arg(user_id)
  AND (sqlc.arg(color)::text = '' OR m.color = sqlc.arg(color)::text)
  AND (sqlc.arg(words)::text = '' OR m.quote ILIKE '%' || sqlc.arg(words)::text || '%' OR m.note ILIKE '%' || sqlc.arg(words)::text || '%')
  AND (m.created_at, m.id) < (sqlc.arg(before_at)::timestamptz, sqlc.arg(before_id)::bigint)
ORDER BY m.created_at DESC, m.id DESC
LIMIT sqlc.arg(lim);

-- name: ListReaderBookmarks :many
SELECT * FROM reader_bookmarks WHERE user_id = $1 AND file_id = $2 ORDER BY created_at, id;

-- name: AddReaderBookmark :one
INSERT INTO reader_bookmarks (user_id, file_id, position, percent, label) VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- name: DeleteReaderBookmark :execrows
DELETE FROM reader_bookmarks WHERE id = $1 AND user_id = $2 AND file_id = $3;

-- name: ListReaderShelves :many
SELECT s.id, s.name, s.created_at, (SELECT count(*) FROM reader_shelf_files f WHERE f.shelf_id = s.id)::bigint AS files
FROM reader_shelves s WHERE s.user_id = $1 ORDER BY lower(s.name);

-- name: AddReaderShelf :one
INSERT INTO reader_shelves (user_id, name) VALUES ($1, $2) RETURNING *;

-- name: RenameReaderShelf :execrows
UPDATE reader_shelves SET name = $3 WHERE id = $1 AND user_id = $2;

-- name: DeleteReaderShelf :execrows
DELETE FROM reader_shelves WHERE id = $1 AND user_id = $2;

-- Putting a file on a shelf: only on one's own shelf.
-- name: AddToReaderShelf :execrows
INSERT INTO reader_shelf_files (shelf_id, file_id)
SELECT s.id, sqlc.arg(file_id) FROM reader_shelves s WHERE s.id = sqlc.arg(shelf_id) AND s.user_id = sqlc.arg(user_id)
ON CONFLICT DO NOTHING;

-- name: RemoveFromReaderShelf :execrows
DELETE FROM reader_shelf_files f USING reader_shelves s
WHERE f.shelf_id = s.id AND s.id = sqlc.arg(shelf_id) AND s.user_id = sqlc.arg(user_id) AND f.file_id = sqlc.arg(file_id);

-- Which of a person's shelves each file is on (the Library).
-- name: ReaderShelfFiles :many
SELECT f.shelf_id, f.file_id FROM reader_shelf_files f JOIN reader_shelves s ON s.id = f.shelf_id WHERE s.user_id = $1;

-- name: DeleteReaderMark :execrows
DELETE FROM reader_marks WHERE id = $1 AND user_id = $2 AND file_id = $3;

-- Where a person is in one file (another device asks before it plays on).
-- name: GetReaderProgress :one
SELECT * FROM reader_progress WHERE user_id = $1 AND file_id = $2;

-- Audiobooks (internal/reader audiobook.go).

-- name: GetReaderAudiobook :one
SELECT * FROM reader_audiobooks WHERE file_id = $1;

-- name: PutReaderAudiobook :exec
INSERT INTO reader_audiobooks (file_id, etag, duration, narrator, has_cover, meta) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (file_id) DO UPDATE SET etag = excluded.etag, duration = excluded.duration, narrator = excluded.narrator,
    has_cover = excluded.has_cover, meta = excluded.meta, read_at = now();

-- The Library's audiobooks in one statement, without their chapters.
-- name: ReaderAudiobookSummaries :many
SELECT file_id, etag, duration, narrator, has_cover FROM reader_audiobooks WHERE file_id = ANY(sqlc.arg(ids)::bigint[]);
