-- Deck (internal/deck): boards, stacks, cards and what hangs on them.

-- Access ---------------------------------------------------------------

-- A person's rights on a board: owner, or the union of the entries that
-- name them, their groups or their teams. member is false when none does.
-- name: DeckBoardAccess :one
SELECT b.id, b.owner_id, b.archived, b.deleted_at,
       (count(a.id) > 0)::boolean AS member,
       coalesce(bool_or(a.can_edit), false)::boolean AS can_edit,
       coalesce(bool_or(a.can_share), false)::boolean AS can_share,
       coalesce(bool_or(a.can_manage), false)::boolean AS can_manage
FROM deck_boards b
LEFT JOIN deck_acl a ON a.board_id = b.id AND (
       (a.kind = 'user' AND a.subject_id = sqlc.arg(user_id)::bigint)
    OR (a.kind = 'group' AND a.subject_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (a.kind = 'team' AND a.subject_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint)))
WHERE b.id = sqlc.arg(board_id)::bigint
GROUP BY b.id;

-- The board (and whether the thing itself is deleted) of a stack, card,
-- label, comment or attachment, for the access check.
-- name: DeckStackBoard :one
SELECT board_id, (deleted_at IS NOT NULL)::boolean AS deleted FROM deck_stacks WHERE id = $1;

-- name: DeckCardBoard :one
SELECT c.board_id, (c.deleted_at IS NOT NULL OR s.deleted_at IS NOT NULL)::boolean AS deleted
FROM deck_cards c JOIN deck_stacks s ON s.id = c.stack_id WHERE c.id = $1;

-- name: DeckLabelBoard :one
SELECT board_id FROM deck_labels WHERE id = $1;

-- name: DeckCommentBoard :one
SELECT c.board_id, (c.deleted_at IS NOT NULL)::boolean AS deleted, m.card_id
FROM deck_comments m JOIN deck_cards c ON c.id = m.card_id WHERE m.id = $1;

-- name: DeckAttachmentBoard :one
SELECT c.board_id, (c.deleted_at IS NOT NULL)::boolean AS deleted, a.card_id
FROM deck_attachments a JOIN deck_cards c ON c.id = a.card_id WHERE a.id = $1;

-- Everyone who may read a board: its owner and every person its entries
-- reach (the live events go to them).
-- name: DeckBoardMembers :many
SELECT owner_id AS user_id FROM deck_boards WHERE id = sqlc.arg(board_id)::bigint
UNION SELECT subject_id FROM deck_acl WHERE board_id = sqlc.arg(board_id)::bigint AND kind = 'user'
UNION SELECT gm.user_id FROM deck_acl a JOIN group_members gm ON gm.group_id = a.subject_id WHERE a.board_id = sqlc.arg(board_id)::bigint AND a.kind = 'group'
UNION SELECT tm.user_id FROM deck_acl a JOIN team_members tm ON tm.team_id = a.subject_id WHERE a.board_id = sqlc.arg(board_id)::bigint AND a.kind = 'team';

-- Boards -----------------------------------------------------------------

-- The boards a person may read, deleted ones too (the navigation offers
-- undo), with their rights.
-- name: DeckBoardsOf :many
SELECT b.id, b.owner_id, b.title, b.color, b.archived, b.deleted_at, b.updated_at,
       coalesce(nullif(u.display_name, ''), u.username)::text AS owner_name,
       (b.owner_id = sqlc.arg(user_id)::bigint)::boolean AS owned,
       coalesce(bool_or(a.can_edit), false)::boolean AS can_edit,
       coalesce(bool_or(a.can_share), false)::boolean AS can_share,
       coalesce(bool_or(a.can_manage), false)::boolean AS can_manage,
       (SELECT count(*) FROM deck_acl x WHERE x.board_id = b.id)::bigint AS shares
FROM deck_boards b
JOIN users u ON u.id = b.owner_id
LEFT JOIN deck_acl a ON a.board_id = b.id AND (
       (a.kind = 'user' AND a.subject_id = sqlc.arg(user_id)::bigint)
    OR (a.kind = 'group' AND a.subject_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
    OR (a.kind = 'team' AND a.subject_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint)))
GROUP BY b.id, u.id
HAVING b.owner_id = sqlc.arg(user_id)::bigint OR count(a.id) > 0
ORDER BY lower(b.title), b.id;

-- name: DeckBoard :one
SELECT b.id, b.owner_id, b.title, b.color, b.archived, b.deleted_at, b.updated_at,
       coalesce(nullif(u.display_name, ''), u.username)::text AS owner_name
FROM deck_boards b JOIN users u ON u.id = b.owner_id WHERE b.id = $1;

-- name: CreateDeckBoard :one
INSERT INTO deck_boards (owner_id, title, color) VALUES ($1, $2, $3) RETURNING id;

-- name: UpdateDeckBoard :exec
UPDATE deck_boards SET title = $2, color = $3, archived = $4, updated_at = now() WHERE id = $1;

-- name: SetDeckBoardDeleted :exec
UPDATE deck_boards SET deleted_at = sqlc.narg(deleted_at), updated_at = now() WHERE id = $1;

-- Boards in the trash longer than the cutoff go for good.
-- name: PurgeDeckBoards :execrows
DELETE FROM deck_boards WHERE deleted_at < $1;

-- name: TouchDeckBoard :exec
UPDATE deck_boards SET updated_at = now() WHERE id = $1;

-- Sharing ----------------------------------------------------------------

-- A board's entries with the names they show.
-- name: DeckACL :many
SELECT a.id, a.kind, a.subject_id, a.can_edit, a.can_share, a.can_manage,
       coalesce(CASE a.kind WHEN 'user' THEN (SELECT coalesce(nullif(display_name, ''), username) FROM users WHERE id = a.subject_id)
                            WHEN 'group' THEN (SELECT name FROM groups WHERE id = a.subject_id)
                            ELSE (SELECT name FROM teams WHERE id = a.subject_id) END, '')::text AS name
FROM deck_acl a WHERE a.board_id = $1 ORDER BY a.id;

-- name: AddDeckACL :one
INSERT INTO deck_acl (board_id, kind, subject_id, can_edit, can_share, can_manage) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (board_id, kind, subject_id) DO UPDATE SET can_edit = EXCLUDED.can_edit, can_share = EXCLUDED.can_share, can_manage = EXCLUDED.can_manage
RETURNING id;

-- name: UpdateDeckACL :execrows
UPDATE deck_acl SET can_edit = $3, can_share = $4, can_manage = $5 WHERE id = $1 AND board_id = $2;

-- name: DeleteDeckACL :one
DELETE FROM deck_acl WHERE id = $1 AND board_id = $2 RETURNING kind, subject_id;

-- name: DeleteDeckUserACL :execrows
DELETE FROM deck_acl WHERE board_id = $1 AND kind = 'user' AND subject_id = $2;

-- Whether these exist: a person, group or team to share with or assign.
-- name: DeckSubjectName :one
SELECT coalesce(CASE sqlc.arg(kind)::text WHEN 'user' THEN (SELECT coalesce(nullif(display_name, ''), username) FROM users WHERE id = sqlc.arg(id)::bigint AND disabled_at IS NULL)
                     WHEN 'group' THEN (SELECT name FROM groups WHERE id = sqlc.arg(id)::bigint)
                     WHEN 'team' THEN (SELECT name FROM teams WHERE id = sqlc.arg(id)::bigint) END, '')::text AS name;

-- People by their user names (an import's assignees and comment authors;
-- a comment's @mentions).
-- name: DeckUsersByName :many
SELECT id, username, coalesce(nullif(display_name, ''), username)::text AS name FROM users
WHERE lower(username) = ANY(sqlc.arg(names)::text[]) AND disabled_at IS NULL;

-- The members of a group or a team.
-- name: DeckSubjectUsers :many
SELECT user_id FROM group_members WHERE sqlc.arg(kind)::text = 'group' AND group_id = sqlc.arg(id)::bigint
UNION SELECT user_id FROM team_members WHERE sqlc.arg(kind)::text = 'team' AND team_id = sqlc.arg(id)::bigint
UNION SELECT sqlc.arg(id)::bigint WHERE sqlc.arg(kind)::text = 'user';

-- Labels -----------------------------------------------------------------

-- name: DeckLabels :many
SELECT id, board_id, title, color FROM deck_labels WHERE board_id = $1 ORDER BY id;

-- name: CreateDeckLabel :one
INSERT INTO deck_labels (board_id, title, color) VALUES ($1, $2, $3) RETURNING id, board_id, title, color;

-- name: UpdateDeckLabel :one
UPDATE deck_labels SET title = $2, color = $3 WHERE id = $1 RETURNING id, board_id, title, color;

-- name: DeleteDeckLabel :exec
DELETE FROM deck_labels WHERE id = $1;

-- Stacks -----------------------------------------------------------------

-- name: DeckStacks :many
SELECT id, board_id, title, position, deleted_at FROM deck_stacks
WHERE board_id = $1 AND (deleted_at IS NULL) = NOT sqlc.arg(deleted)::boolean ORDER BY position, id;

-- name: DeckStack :one
SELECT id, board_id, title, position, deleted_at FROM deck_stacks WHERE id = $1;

-- Taking a stack's row lock serialises every change to its order.
-- name: LockDeckStack :one
SELECT id FROM deck_stacks WHERE id = $1 FOR UPDATE;

-- name: LockDeckBoard :one
SELECT id FROM deck_boards WHERE id = $1 FOR UPDATE;

-- name: CreateDeckStack :one
INSERT INTO deck_stacks (board_id, title, position) VALUES ($1, $2, $3) RETURNING id, board_id, title, position, deleted_at;

-- name: RenameDeckStack :exec
UPDATE deck_stacks SET title = $2 WHERE id = $1;

-- name: SetDeckStackPosition :exec
UPDATE deck_stacks SET position = $2 WHERE id = $1;

-- name: SetDeckStackDeleted :exec
UPDATE deck_stacks SET deleted_at = sqlc.narg(deleted_at) WHERE id = $1;

-- The positions of a board's stacks in order (live ones and deleted ones
-- keep one order, so a restored stack comes back where it was).
-- name: DeckStackPositions :many
SELECT id, position FROM deck_stacks WHERE board_id = $1 ORDER BY position, id;

-- name: RenumberDeckStacks :exec
UPDATE deck_stacks s SET position = r.n * 1024
FROM (SELECT id, row_number() OVER (ORDER BY position, id) AS n FROM deck_stacks x WHERE x.board_id = sqlc.arg(board_id)::bigint) r
WHERE s.id = r.id;

-- Cards ------------------------------------------------------------------

-- The columns every card listing reads, with its counts.
-- name: DeckCards :many
SELECT c.id, c.board_id, c.stack_id, c.title, c.description, c.position, c.owner_id, c.due_at, c.done_at, c.archived,
       c.deleted_at, c.created_at, c.updated_at, c.version, c.start_at, c.cover_id,
       (SELECT count(*) FROM deck_comments m WHERE m.card_id = c.id)::bigint AS comments,
       (SELECT count(*) FROM deck_attachments t WHERE t.card_id = c.id)::bigint AS attachments
FROM deck_cards c
WHERE c.board_id = $1 AND c.deleted_at IS NULL AND c.archived = sqlc.arg(archived)::boolean
  AND c.stack_id IN (SELECT id FROM deck_stacks WHERE board_id = $1 AND deleted_at IS NULL)
ORDER BY c.position, c.id;

-- name: DeckCardsByID :many
SELECT c.id, c.board_id, c.stack_id, c.title, c.description, c.position, c.owner_id, c.due_at, c.done_at, c.archived,
       c.deleted_at, c.created_at, c.updated_at, c.version, c.start_at, c.cover_id,
       (SELECT count(*) FROM deck_comments m WHERE m.card_id = c.id)::bigint AS comments,
       (SELECT count(*) FROM deck_attachments t WHERE t.card_id = c.id)::bigint AS attachments
FROM deck_cards c WHERE c.id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY c.position, c.id;

-- A board's deleted cards (those in live stacks) and its deleted stacks,
-- for restoring.
-- name: DeckDeletedCards :many
SELECT c.id, c.stack_id, c.title, c.deleted_at FROM deck_cards c JOIN deck_stacks s ON s.id = c.stack_id
WHERE c.board_id = $1 AND c.deleted_at IS NOT NULL AND s.deleted_at IS NULL ORDER BY c.deleted_at DESC LIMIT 200;

-- name: DeckCardLabels :many
SELECT cl.card_id, cl.label_id FROM deck_card_labels cl WHERE cl.card_id = ANY(sqlc.arg(ids)::bigint[]);

-- name: DeckCardAssignees :many
SELECT a.card_id, a.kind, a.subject_id,
       coalesce(CASE a.kind WHEN 'user' THEN (SELECT coalesce(nullif(display_name, ''), username) FROM users WHERE id = a.subject_id)
                            WHEN 'group' THEN (SELECT name FROM groups WHERE id = a.subject_id)
                            ELSE (SELECT name FROM teams WHERE id = a.subject_id) END, '')::text AS name
FROM deck_assignees a WHERE a.card_id = ANY(sqlc.arg(ids)::bigint[]) ORDER BY a.card_id, a.kind, a.subject_id;

-- name: CreateDeckCard :one
INSERT INTO deck_cards (board_id, stack_id, title, description, position, owner_id, due_at, done_at, archived, created_at, updated_at, start_at)
VALUES ($1, $2, $3, $4, $5, sqlc.narg(owner_id), sqlc.narg(due_at), sqlc.narg(done_at), $6, sqlc.arg(created_at), sqlc.arg(created_at), sqlc.narg(start_at))
RETURNING id;

-- A card held until the transaction ends, so that two changes at once
-- each start from what the other left.
-- name: LockDeckCard :exec
SELECT id FROM deck_cards WHERE id = $1 FOR UPDATE;

-- name: UpdateDeckCard :exec
UPDATE deck_cards SET title = $2, description = $3, due_at = sqlc.narg(due_at), done_at = sqlc.narg(done_at), archived = $4,
    start_at = sqlc.narg(start_at), updated_at = now(), version = version + 1
WHERE id = $1;

-- A card's cover: one of its own attachments (the statement checks it is
-- the card's), or none.
-- name: SetDeckCardCover :execrows
UPDATE deck_cards c SET cover_id = sqlc.narg(cover_id), updated_at = now(), version = version + 1
WHERE c.id = sqlc.arg(id) AND (sqlc.narg(cover_id)::bigint IS NULL
    OR EXISTS (SELECT 1 FROM deck_attachments a WHERE a.id = sqlc.narg(cover_id)::bigint AND a.card_id = c.id));

-- A picture just attached becomes the cover of a card that has none.
-- name: SetDeckCardCoverIfNone :execrows
UPDATE deck_cards SET cover_id = sqlc.arg(cover_id)::bigint WHERE id = sqlc.arg(id) AND cover_id IS NULL;

-- Links ----------------------------------------------------------------------

-- How many live cards each of these cards is linked to (the tile's count).
-- name: DeckCardLinkCounts :many
SELECT x.card_id::bigint AS card_id, count(*)::bigint AS links FROM (
    SELECT l.card_id, l.other_id AS linked FROM deck_card_links l WHERE l.card_id = ANY(sqlc.arg(ids)::bigint[])
    UNION ALL SELECT l.other_id, l.card_id FROM deck_card_links l WHERE l.other_id = ANY(sqlc.arg(ids)::bigint[])
) x JOIN deck_cards o ON o.id = x.linked AND o.deleted_at IS NULL
GROUP BY x.card_id;

-- The live cards one card is linked to, with where they are (the reader's
-- access to each is checked by the caller).
-- name: DeckCardLinks :many
SELECT o.id, o.board_id, o.title, o.due_at, o.done_at, o.archived, b.title AS board_title, b.color AS board_color, s.title AS stack_title,
       (b.deleted_at IS NOT NULL OR s.deleted_at IS NOT NULL)::boolean AS gone
FROM (SELECT l.other_id AS id FROM deck_card_links l WHERE l.card_id = sqlc.arg(card_id)::bigint
      UNION ALL SELECT l.card_id FROM deck_card_links l WHERE l.other_id = sqlc.arg(card_id)::bigint) x
JOIN deck_cards o ON o.id = x.id AND o.deleted_at IS NULL
JOIN deck_boards b ON b.id = o.board_id
JOIN deck_stacks s ON s.id = o.stack_id
ORDER BY lower(o.title), o.id;

-- name: AddDeckCardLink :execrows
INSERT INTO deck_card_links (card_id, other_id, added_by) VALUES (least(sqlc.arg(a)::bigint, sqlc.arg(b)::bigint), greatest(sqlc.arg(a)::bigint, sqlc.arg(b)::bigint), sqlc.narg(added_by))
ON CONFLICT DO NOTHING;

-- name: DeleteDeckCardLink :execrows
DELETE FROM deck_card_links WHERE card_id = least(sqlc.arg(a)::bigint, sqlc.arg(b)::bigint) AND other_id = greatest(sqlc.arg(a)::bigint, sqlc.arg(b)::bigint);

-- Notifications per board ----------------------------------------------------

-- name: DeckBoardNotify :one
SELECT coalesce((SELECT notify FROM deck_board_prefs WHERE board_id = sqlc.arg(board_id)::bigint AND user_id = sqlc.arg(user_id)::bigint), 'mine')::text AS notify;

-- The people of a board who chose a setting other than the default.
-- name: DeckBoardNotifyAll :many
SELECT user_id, notify FROM deck_board_prefs WHERE board_id = $1;

-- name: SetDeckBoardNotify :exec
INSERT INTO deck_board_prefs (board_id, user_id, notify) VALUES ($1, $2, $3)
ON CONFLICT (board_id, user_id) DO UPDATE SET notify = EXCLUDED.notify;

-- name: ClearDeckBoardNotify :exec
DELETE FROM deck_board_prefs WHERE board_id = $1 AND user_id = $2;

-- name: SetDeckCardDeleted :exec
UPDATE deck_cards SET deleted_at = sqlc.narg(deleted_at), updated_at = now(), version = version + 1 WHERE id = $1;

-- name: PlaceDeckCard :exec
UPDATE deck_cards SET board_id = $2, stack_id = $3, position = $4, updated_at = now(), version = version + 1 WHERE id = $1;

-- name: BumpDeckCard :exec
UPDATE deck_cards SET updated_at = now(), version = version + 1 WHERE id = $1;

-- The positions of a stack's cards in order (archived and deleted ones
-- keep their place too).
-- name: DeckCardPositions :many
SELECT id, position FROM deck_cards WHERE stack_id = $1 ORDER BY position, id;

-- name: RenumberDeckCards :exec
UPDATE deck_cards c SET position = r.n * 1024
FROM (SELECT id, row_number() OVER (ORDER BY position, id) AS n FROM deck_cards x WHERE x.stack_id = sqlc.arg(stack_id)::bigint) r
WHERE c.id = r.id;

-- name: ArchiveDeckStackCards :many
UPDATE deck_cards SET archived = true, updated_at = now(), version = version + 1
WHERE stack_id = $1 AND archived = false AND deleted_at IS NULL RETURNING id;

-- name: ClearDeckCardLabels :exec
DELETE FROM deck_card_labels WHERE card_id = $1;

-- name: AddDeckCardLabels :exec
INSERT INTO deck_card_labels (card_id, label_id)
SELECT $1, l.id FROM deck_labels l WHERE l.id = ANY(sqlc.arg(label_ids)::bigint[]) AND l.board_id = sqlc.arg(board_id)::bigint
ON CONFLICT DO NOTHING;

-- name: ClearDeckAssignees :exec
DELETE FROM deck_assignees WHERE card_id = $1;

-- name: AddDeckAssignee :exec
INSERT INTO deck_assignees (card_id, kind, subject_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- Upcoming and due ---------------------------------------------------------

-- Cards with a due date on the boards a person may read, not done, not
-- archived, in live stacks of live boards, between two times; mine: only
-- those assigned to them (as a person, or through a group or team) or to
-- nobody.
-- name: DeckDueCards :many
SELECT c.id, c.board_id, c.stack_id, c.title, c.due_at, c.done_at, b.title AS board_title, b.color AS board_color, s.title AS stack_title, c.start_at
FROM deck_cards c
JOIN deck_boards b ON b.id = c.board_id
JOIN deck_stacks s ON s.id = c.stack_id
WHERE c.due_at IS NOT NULL AND c.due_at >= sqlc.arg(from_at) AND coalesce(c.start_at, c.due_at) < sqlc.arg(to_at)
  AND c.deleted_at IS NULL AND c.archived = false AND c.done_at IS NULL
  AND s.deleted_at IS NULL AND b.deleted_at IS NULL AND b.archived = false
  AND (b.owner_id = sqlc.arg(user_id)::bigint OR EXISTS (
        SELECT 1 FROM deck_acl a WHERE a.board_id = b.id AND (
              (a.kind = 'user' AND a.subject_id = sqlc.arg(user_id)::bigint)
           OR (a.kind = 'group' AND a.subject_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
           OR (a.kind = 'team' AND a.subject_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint)))))
  AND (NOT sqlc.arg(mine)::boolean OR NOT EXISTS (SELECT 1 FROM deck_assignees x WHERE x.card_id = c.id) OR EXISTS (
        SELECT 1 FROM deck_assignees x WHERE x.card_id = c.id AND (
              (x.kind = 'user' AND x.subject_id = sqlc.arg(user_id)::bigint)
           OR (x.kind = 'group' AND x.subject_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
           OR (x.kind = 'team' AND x.subject_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint)))))
ORDER BY c.due_at, c.id
LIMIT sqlc.arg(lim);

-- What the due reminder needs to know of a card.
-- name: DeckCardDue :one
SELECT c.id, c.board_id, c.title, c.due_at, c.done_at, c.archived, c.owner_id,
       (c.deleted_at IS NOT NULL OR s.deleted_at IS NOT NULL OR b.deleted_at IS NOT NULL OR b.archived)::boolean AS gone,
       b.title AS board_title
FROM deck_cards c JOIN deck_stacks s ON s.id = c.stack_id JOIN deck_boards b ON b.id = c.board_id
WHERE c.id = $1;

-- Search -------------------------------------------------------------------

-- Cards on boards a person may read matching words, best first, a page
-- of the order at a time (the id ends it: no card twice, none skipped).
-- name: SearchDeckCards :many
SELECT c.id, c.board_id, c.title, left(c.description, 200)::text AS snippet, b.title AS board_title, s.title AS stack_title, c.due_at
FROM deck_cards c
JOIN deck_boards b ON b.id = c.board_id
JOIN deck_stacks s ON s.id = c.stack_id
WHERE c.deleted_at IS NULL AND s.deleted_at IS NULL AND b.deleted_at IS NULL
  AND (c.search @@ to_tsquery('simple', sqlc.arg(query)::text) OR c.title ILIKE '%' || sqlc.arg(pattern)::text || '%')
  AND (b.owner_id = sqlc.arg(user_id)::bigint OR EXISTS (
        SELECT 1 FROM deck_acl a WHERE a.board_id = b.id AND (
              (a.kind = 'user' AND a.subject_id = sqlc.arg(user_id)::bigint)
           OR (a.kind = 'group' AND a.subject_id IN (SELECT group_id FROM group_members WHERE user_id = sqlc.arg(user_id)::bigint))
           OR (a.kind = 'team' AND a.subject_id IN (SELECT team_id FROM team_members WHERE user_id = sqlc.arg(user_id)::bigint)))))
ORDER BY ts_rank(c.search, to_tsquery('simple', sqlc.arg(query)::text)) DESC, c.updated_at DESC, c.id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- Comments -----------------------------------------------------------------

-- name: DeckComments :many
SELECT m.id, m.card_id, m.author_id, m.body, m.created_at, m.edited_at,
       coalesce(nullif(u.display_name, ''), u.username, '')::text AS author_name
FROM deck_comments m LEFT JOIN users u ON u.id = m.author_id
WHERE m.card_id = $1 ORDER BY m.id;

-- name: DeckComment :one
SELECT id, card_id, author_id, body, created_at, edited_at FROM deck_comments WHERE id = $1;

-- name: CreateDeckComment :one
INSERT INTO deck_comments (card_id, author_id, body, created_at) VALUES ($1, sqlc.narg(author_id), $2, sqlc.arg(created_at)) RETURNING id;

-- name: EditDeckComment :exec
UPDATE deck_comments SET body = $2, edited_at = now() WHERE id = $1;

-- name: DeleteDeckComment :exec
DELETE FROM deck_comments WHERE id = $1;

-- Attachments --------------------------------------------------------------

-- name: DeckAttachments :many
SELECT a.id, a.card_id, a.file_id, a.added_by, a.name, a.size, a.mime, a.created_at,
       coalesce(nullif(u.display_name, ''), u.username)::text AS added_by_name
FROM deck_attachments a JOIN users u ON u.id = a.added_by WHERE a.card_id = $1 ORDER BY a.id;

-- name: DeckAttachment :one
SELECT id, card_id, file_id, added_by, name, size, mime, created_at FROM deck_attachments WHERE id = $1;

-- name: CreateDeckAttachment :one
INSERT INTO deck_attachments (card_id, file_id, added_by, name, size, mime) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id;

-- Every attachment on a board's live cards (an export, a duplicate).
-- name: DeckBoardAttachments :many
SELECT a.id, a.card_id, a.file_id, a.added_by, a.name, a.size, a.mime, a.created_at
FROM deck_attachments a JOIN deck_cards c ON c.id = a.card_id
WHERE c.board_id = $1 AND c.deleted_at IS NULL ORDER BY a.card_id, a.id;

-- Take a card's attachments off that nobody of these people added.
-- name: LeaveDeckAttachments :execrows
DELETE FROM deck_attachments WHERE card_id = sqlc.arg(card_id) AND NOT added_by = ANY(sqlc.arg(members)::bigint[]);

-- name: DeleteDeckAttachment :exec
DELETE FROM deck_attachments WHERE id = $1;

-- Activity -----------------------------------------------------------------

-- name: AddDeckActivity :exec
INSERT INTO deck_activity (board_id, card_id, actor_id, action, details) VALUES ($1, sqlc.narg(card_id), sqlc.narg(actor_id), $2, $3);

-- name: DeckActivity :many
SELECT a.id, a.board_id, a.card_id, a.actor_id, a.action, a.details, a.at,
       coalesce(nullif(u.display_name, ''), u.username, '')::text AS actor_name
FROM deck_activity a LEFT JOIN users u ON u.id = a.actor_id
WHERE a.board_id = sqlc.arg(board_id)::bigint AND (sqlc.arg(card_id)::bigint = 0 OR a.card_id = sqlc.arg(card_id)::bigint)
  AND (sqlc.arg(before)::bigint = 0 OR a.id < sqlc.arg(before)::bigint)
ORDER BY a.id DESC LIMIT sqlc.arg(lim);

-- Everyone who may read a board, by name.
-- name: DeckBoardPeople :many
SELECT u.id, u.username, coalesce(nullif(u.display_name, ''), u.username)::text AS name FROM users u
WHERE u.disabled_at IS NULL AND u.id IN (
    SELECT owner_id FROM deck_boards WHERE id = sqlc.arg(board_id)::bigint
    UNION SELECT subject_id FROM deck_acl WHERE board_id = sqlc.arg(board_id)::bigint AND kind = 'user'
    UNION SELECT gm.user_id FROM deck_acl a JOIN group_members gm ON gm.group_id = a.subject_id WHERE a.board_id = sqlc.arg(board_id)::bigint AND a.kind = 'group'
    UNION SELECT tm.user_id FROM deck_acl a JOIN team_members tm ON tm.team_id = a.subject_id WHERE a.board_id = sqlc.arg(board_id)::bigint AND a.kind = 'team')
ORDER BY lower(coalesce(nullif(u.display_name, ''), u.username)), u.id;

-- People's user names and names (an export names people by user name).
-- name: DeckUsersByID :many
SELECT id, username, coalesce(nullif(display_name, ''), username)::text AS name FROM users WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND kind <> 'remote';

-- Groups and teams by name, without regard to case (an import's
-- participants).
-- name: DeckGroupsByName :many
SELECT id, name FROM groups WHERE lower(name) = ANY(sqlc.arg(names)::text[]);

-- name: DeckTeamsByName :many
SELECT id, name FROM teams WHERE lower(name) = ANY(sqlc.arg(names)::text[]);

-- name: DeckGroupTeamNames :many
SELECT 'group'::text AS kind, id, name FROM groups WHERE id = ANY(sqlc.arg(group_ids)::bigint[])
UNION ALL SELECT 'team'::text, id, name FROM teams WHERE id = ANY(sqlc.arg(team_ids)::bigint[]);

-- The people a board's cards and comments name (an export's authors and
-- card owners).
-- name: DeckBoardAuthors :many
SELECT DISTINCT m.author_id::bigint AS id FROM deck_comments m JOIN deck_cards c ON c.id = m.card_id
WHERE c.board_id = sqlc.arg(board_id)::bigint AND m.author_id IS NOT NULL
UNION SELECT DISTINCT x.owner_id::bigint FROM deck_cards x WHERE x.board_id = sqlc.arg(board_id)::bigint AND x.owner_id IS NOT NULL;

-- The groups and teams a board is shared with or its cards assigned to.
-- name: DeckBoardSubjects :many
SELECT x.kind, x.subject_id FROM deck_acl x WHERE x.board_id = sqlc.arg(board_id)::bigint AND x.kind <> 'user'
UNION SELECT a.kind, a.subject_id FROM deck_assignees a JOIN deck_cards c ON c.id = a.card_id WHERE c.board_id = sqlc.arg(board_id)::bigint AND a.kind <> 'user';
