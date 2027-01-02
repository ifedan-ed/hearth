-- name: RetentionOf :one
-- A person's retention (O7): the longest keep_days of the policies
-- covering them, and whether a legal hold is on them.
SELECT coalesce((SELECT max(p.keep_days) FROM security_policies p
        WHERE p.group_id IS NULL OR p.group_id IN (SELECT m.group_id FROM group_members m WHERE m.user_id = $1)), 0)::int AS keep_days,
    EXISTS (SELECT 1 FROM legal_holds h WHERE h.user_id = $1) AS held;

-- name: ExpiredTrashFree :many
-- Trash deleted before $1 that no retention keeps: not a held person's,
-- and past the longest keep_days of the policies covering its owner
-- (people's own files' trash: "home:<id>"); in a space's library ("lib:",
-- "tf:"), not while the library or its space is held, and past the
-- library's retention days.
SELECT t.* FROM trash_items t
WHERE t.deleted_at < $1
  AND NOT (t.owner_key LIKE 'home:%' AND (
      EXISTS (SELECT 1 FROM legal_holds h WHERE t.owner_key = 'home:' || h.user_id)
      OR t.deleted_at >= now() - make_interval(days => coalesce((SELECT max(p.keep_days) FROM security_policies p
          WHERE p.group_id IS NULL OR p.group_id IN (SELECT m.group_id FROM group_members m WHERE 'home:' || m.user_id = t.owner_key)), 0))))
  AND NOT EXISTS (SELECT 1 FROM space_libraries l WHERE l.storage_key = t.owner_key AND (
      l.hold OR EXISTS (SELECT 1 FROM space_legal_holds sh WHERE sh.space_id = l.space_id)
      OR t.deleted_at >= now() - make_interval(days => coalesce(l.retention_days, 0))))
ORDER BY t.id LIMIT 500;

-- name: RetentionOfLibrary :one
-- A library's retention: its retention days and whether it, or its space
-- (an admin's legal hold), is held. No row: not a library.
SELECT coalesce(l.retention_days, 0)::int AS keep_days,
    (l.hold OR EXISTS (SELECT 1 FROM space_legal_holds sh WHERE sh.space_id = l.space_id))::boolean AS held
FROM space_libraries l WHERE l.storage_key = $1;

-- name: SpaceHeld :one
SELECT EXISTS (SELECT 1 FROM space_legal_holds WHERE space_id = $1)::boolean;

-- name: UserHeld :one
SELECT EXISTS (SELECT 1 FROM legal_holds WHERE user_id = $1)::boolean;

-- name: ListSpaceLegalHolds :many
SELECT h.space_id, h.reason, h.held_at, s.title, coalesce(b.username, '')::text AS held_by_name
FROM space_legal_holds h JOIN spaces s ON s.id = h.space_id LEFT JOIN users b ON b.id = h.held_by
ORDER BY lower(s.title), h.space_id;

-- name: PutSpaceLegalHold :one
INSERT INTO space_legal_holds (space_id, reason, held_by) VALUES ($1, $2, $3)
ON CONFLICT (space_id) DO UPDATE SET reason = excluded.reason
RETURNING (xmax = 0)::boolean AS made;

-- name: DeleteSpaceLegalHold :execrows
DELETE FROM space_legal_holds WHERE space_id = $1;

-- name: LegalHoldsForMail :many
-- People under a hold (one, or every one with user_id 0) with all their
-- mailboxes on Hearth Mail and the hold recorded there (empty: none).
SELECT h.user_id, h.reason, h.mail_hold, array_agg(p.remote_id ORDER BY p.id)::text[] AS remote_ids
FROM legal_holds h JOIN mail_provisioned p ON p.user_id = h.user_id
WHERE sqlc.arg(user_id)::bigint = 0 OR h.user_id = sqlc.arg(user_id)::bigint
GROUP BY h.user_id;

-- name: SetLegalHoldMail :execrows
-- Records the mail server's hold id while the person's hold is still on.
UPDATE legal_holds SET mail_hold = $2 WHERE user_id = $1;

-- name: MailHoldInUse :one
-- Whether a mail server hold is the one of a hold that is on.
SELECT EXISTS (SELECT 1 FROM legal_holds WHERE mail_hold = $1)::bool;

-- name: LegalHoldMail :one
SELECT mail_hold FROM legal_holds WHERE user_id = $1;

-- name: ListLegalHolds :many
SELECT h.user_id, h.reason, h.held_at, h.mail_hold, u.username, u.display_name, coalesce(b.username, '')::text AS held_by_name
FROM legal_holds h JOIN users u ON u.id = h.user_id LEFT JOIN users b ON b.id = h.held_by
ORDER BY lower(u.username);

-- name: PutLegalHold :one
INSERT INTO legal_holds (user_id, reason, held_by) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET reason = excluded.reason
RETURNING (xmax = 0)::boolean AS made;

-- name: DeleteLegalHold :one
-- Ends a hold; its mail server hold's id comes back to be released.
DELETE FROM legal_holds WHERE user_id = $1 RETURNING mail_hold;

-- name: TeamSpaceHeld :one
-- Whether a team's space is under a legal hold (the team cannot go).
SELECT EXISTS (SELECT 1 FROM space_legal_holds h JOIN spaces s ON s.id = h.space_id WHERE s.team_id = $1)::boolean;

-- name: AloneInHeldTeam :one
-- Whether a person is the only member of a team whose space is under a
-- legal hold, or has a library or a file on hold or a file its library's
-- retention keeps: the team would go with them, and it cannot.
SELECT EXISTS (SELECT 1 FROM team_members m JOIN spaces s ON s.team_id = m.team_id
    WHERE m.user_id = $1 AND NOT EXISTS (SELECT 1 FROM team_members o WHERE o.team_id = m.team_id AND o.user_id <> m.user_id)
      AND (EXISTS (SELECT 1 FROM space_legal_holds h WHERE h.space_id = s.id)
           OR EXISTS (SELECT 1 FROM space_libraries l WHERE l.space_id = s.id
                      AND (l.hold OR EXISTS (SELECT 1 FROM space_doc_meta d WHERE d.library_id = l.id
                          AND (d.hold OR d.added_at > now() - make_interval(days => l.retention_days)))))))::boolean;
