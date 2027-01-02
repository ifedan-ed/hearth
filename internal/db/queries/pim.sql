-- Calendars, address books and tasks (internal/pim).

-- name: CreateCollection :one
-- An address already taken returns no row (pgx.ErrNoRows) instead of a
-- unique violation: two first requests of a new account both making its
-- Personal calendar is ordinary, not an error worth Postgres' log.
INSERT INTO pim_collections (owner_id, kind, uri, name, description, color, sort_order, timezone, components, source_url, refresh_seconds)
VALUES (@owner_id, @kind, @uri, @name, @description, @color, @sort_order, @timezone, @components::text[], @source_url, @refresh_seconds)
ON CONFLICT (owner_id, kind, uri) DO NOTHING
RETURNING *;

-- name: GetCollection :one
SELECT * FROM pim_collections WHERE id = $1;

-- name: CollectionByURI :one
SELECT * FROM pim_collections WHERE owner_id = $1 AND kind = $2 AND uri = $3;

-- name: CollectionByPublishToken :one
SELECT * FROM pim_collections WHERE publish_token = $1;

-- name: OwnCollections :many
SELECT * FROM pim_collections WHERE owner_id = $1 ORDER BY sort_order, id;

-- name: CountOwnCollections :one
SELECT count(*) FROM pim_collections WHERE owner_id = $1 AND kind = $2;

-- name: SharedCollections :many
-- Collections others share with this user, directly or through a group or
-- team, with the best access any of those shares gives.
SELECT c.*, u.username AS owner_name, bool_or(s.writable)::boolean AS writable
FROM pim_shares s
JOIN pim_collections c ON c.id = s.collection_id
JOIN users u ON u.id = c.owner_id
WHERE c.owner_id <> @user_id AND (
    s.with_user_id = @user_id
    OR s.with_group_id IN (SELECT group_id FROM group_members WHERE group_members.user_id = @user_id)
    OR s.with_team_id IN (SELECT team_id FROM team_members WHERE team_members.user_id = @user_id))
GROUP BY c.id, u.username
ORDER BY c.sort_order, c.id;

-- name: ShareAccess :one
-- Whether a user reaches a collection through a share, and if it is writable.
SELECT coalesce(bool_or(s.writable), false)::boolean AS writable, count(*) > 0 AS shared
FROM pim_shares s
WHERE s.collection_id = @collection_id AND (
    s.with_user_id = @user_id
    OR s.with_group_id IN (SELECT group_id FROM group_members WHERE group_members.user_id = @user_id)
    OR s.with_team_id IN (SELECT team_id FROM team_members WHERE team_members.user_id = @user_id));

-- name: UpdateCollection :one
UPDATE pim_collections SET name = @name, description = @description, color = @color, sort_order = @sort_order,
    timezone = @timezone, components = @components::text[], source_url = @source_url, refresh_seconds = @refresh_seconds, updated_at = now()
WHERE id = @id
RETURNING *;

-- Holds a person's calendars, or their address books, while one of them
-- is deleted: of two deletions at once, the second counts what the first
-- left. In the order of MoveObjectWith's two.
-- name: LockOwnCollections :many
SELECT id FROM pim_collections WHERE owner_id = $1 AND kind = $2 ORDER BY id FOR UPDATE;

-- name: DeleteCollection :exec
DELETE FROM pim_collections WHERE id = $1;

-- name: SetPublishToken :exec
UPDATE pim_collections SET publish_token = sqlc.narg(token), updated_at = now() WHERE id = @id;

-- name: SetRefreshResult :exec
UPDATE pim_collections SET refreshed_at = now(), refresh_error = @refresh_error WHERE id = @id;

-- name: DueSubscriptions :many
SELECT * FROM pim_collections
WHERE kind = 'subscription' AND (refreshed_at IS NULL OR refreshed_at + make_interval(secs => greatest(refresh_seconds, 300)) <= now())
ORDER BY refreshed_at NULLS FIRST
LIMIT $1;

-- name: BumpSyncToken :one
UPDATE pim_collections SET sync_token = sync_token + 1, updated_at = now() WHERE id = $1 RETURNING sync_token;

-- name: AddChange :exec
INSERT INTO pim_changes (collection_id, token, uri, deleted) VALUES ($1, $2, $3, $4)
ON CONFLICT (collection_id, token, uri) DO UPDATE SET deleted = excluded.deleted;

-- name: ChangesSince :many
-- The latest change per resource after a token.
SELECT DISTINCT ON (uri) uri, deleted, token FROM pim_changes
WHERE collection_id = $1 AND token > $2
ORDER BY uri, token DESC;

-- name: OldestChange :one
SELECT coalesce(min(token), 0)::bigint FROM pim_changes WHERE collection_id = $1;

-- name: TrimChanges :execrows
-- Keeps a collection's changes of the last days, and always its last 1000.
DELETE FROM pim_changes c
WHERE c.changed_at < $1
  AND c.token < (SELECT coalesce(min(t.token), 0) FROM (
        SELECT token FROM pim_changes x WHERE x.collection_id = c.collection_id ORDER BY token DESC LIMIT 1000) t);

-- name: GetObject :one
SELECT * FROM pim_objects WHERE collection_id = $1 AND uri = $2;

-- name: GetObjectByID :one
SELECT * FROM pim_objects WHERE id = $1;

-- name: ObjectByUID :one
SELECT * FROM pim_objects WHERE collection_id = $1 AND uid = $2;

-- name: ObjectsByUIDIn :many
SELECT * FROM pim_objects WHERE collection_id = ANY(sqlc.arg(collections)::bigint[]) AND uid = sqlc.arg(uid);

-- name: ListObjects :many
SELECT * FROM pim_objects WHERE collection_id = $1 ORDER BY uri;

-- name: ListObjectMeta :many
-- Addresses and etags only (a PROPFIND Depth 1).
SELECT id, uri, etag, component, size, modified_at, uid FROM pim_objects WHERE collection_id = $1 ORDER BY uri;

-- name: ObjectsByURI :many
SELECT * FROM pim_objects WHERE collection_id = @collection_id AND uri = ANY(@uris::text[]);

-- name: ObjectsInRange :many
-- Objects that may fall in [start, end): the stored span overlaps it.
-- Callers check occurrences exactly afterwards.
SELECT * FROM pim_objects
WHERE collection_id = @collection_id
  AND (sqlc.narg(component)::text IS NULL OR component = sqlc.narg(component)::text)
  AND (first_start IS NULL OR first_start < @range_end)
  AND (last_end IS NULL OR last_end > @range_start)
ORDER BY first_start NULLS FIRST, id;

-- name: MeetingsToCome :many
-- A calendar's events with attendees or a meeting that may not be over, a
-- batch at a time by id. Callers check who organizes one and its times
-- (last_end is widened). Left out are bookings, which Appointments
-- follows, and an event its owner also keeps in another calendar: that
-- meeting goes on there.
SELECT o.* FROM pim_objects o
WHERE o.collection_id = @collection_id AND o.id > @after AND o.component = 'VEVENT'
  AND (o.last_end IS NULL OR o.last_end > @since)
  AND (strpos(o.data, chr(10) || 'ATTENDEE') > 0 OR strpos(o.data, chr(10) || @meeting_prop::text) > 0)
  AND NOT EXISTS (SELECT 1 FROM appt_bookings b WHERE b.event_uid = o.uid)
  AND NOT EXISTS (SELECT 1 FROM pim_objects x JOIN pim_collections c ON c.id = x.collection_id
      WHERE x.uid = o.uid AND x.collection_id <> o.collection_id AND c.owner_id = @owner_id AND c.kind = 'calendar')
ORDER BY o.id LIMIT @n;

-- name: ObjectsOfComponent :many
SELECT * FROM pim_objects WHERE collection_id = $1 AND component = $2 ORDER BY id;

-- name: SearchObjects :many
-- Text search across the collections given (title, emails, places...).
SELECT * FROM pim_objects
WHERE collection_id = ANY(@collection_ids::bigint[])
  AND (sqlc.narg(component)::text IS NULL OR component = sqlc.narg(component)::text)
  AND search_text ILIKE '%' || @query::text || '%'
ORDER BY title, id
LIMIT @lim;

-- name: InsertObject :one
INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, first_start, last_end, title, search_text)
VALUES (@collection_id, @uri, @uid, @etag, @component, @data, @size, @first_start, @last_end, @title, @search_text)
RETURNING *;

-- name: UpdateObject :one
UPDATE pim_objects SET uid = @uid, etag = @etag, component = @component, data = @data, size = @size,
    first_start = @first_start, last_end = @last_end, title = @title, search_text = @search_text, modified_at = now()
WHERE id = @id AND collection_id = @collection_id AND uri = @uri AND etag = @previous_tag
RETURNING *;

-- name: DeleteObject :execrows
DELETE FROM pim_objects
WHERE id = @id AND collection_id = @collection_id AND uri = @uri AND etag = @previous_tag;

-- name: DeleteMoveTarget :one
DELETE FROM pim_objects WHERE collection_id = @collection_id AND uri = @uri RETURNING *;

-- name: MoveObject :one
UPDATE pim_objects SET collection_id = @to_collection, uri = @uri, modified_at = now()
WHERE id = @id AND collection_id = @from_collection AND uri = @from_uri AND etag = @previous_tag
RETURNING *;

-- name: CollectionUsage :one
SELECT count(*)::bigint AS objects, coalesce(sum(size), 0)::bigint AS bytes FROM pim_objects WHERE collection_id = $1;

-- name: CreatePimShare :one
INSERT INTO pim_shares (collection_id, share_type, with_user_id, with_group_id, with_team_id, writable)
VALUES (@collection_id, @share_type, sqlc.narg(with_user_id), sqlc.narg(with_group_id), sqlc.narg(with_team_id), @writable)
ON CONFLICT (collection_id, share_type, coalesce(with_user_id, with_group_id, with_team_id)) DO UPDATE SET writable = excluded.writable
RETURNING *;

-- name: PimSharesOf :many
SELECT s.*, coalesce(u.username, g.name, t.name, '')::text AS with_name, coalesce(u.display_name, '')::text AS with_display
FROM pim_shares s
LEFT JOIN users u ON u.id = s.with_user_id
LEFT JOIN groups g ON g.id = s.with_group_id
LEFT JOIN teams t ON t.id = s.with_team_id
WHERE s.collection_id = $1
ORDER BY s.id;

-- name: DeletePimShare :exec
DELETE FROM pim_shares WHERE id = $1 AND collection_id = $2;

-- name: DeleteUserPimShare :exec
-- A sharee leaving a collection shared with them directly.
DELETE FROM pim_shares WHERE collection_id = $1 AND with_user_id = $2;

-- name: UsersWithAccess :many
-- Everyone who sees a collection: its owner and every sharee, groups and
-- teams expanded. Reminders and live updates go to them.
SELECT c.owner_id AS user_id FROM pim_collections c WHERE c.id = @collection_id
UNION
SELECT s.with_user_id FROM pim_shares s WHERE s.collection_id = @collection_id AND s.with_user_id IS NOT NULL
UNION
SELECT gm.user_id FROM pim_shares s JOIN group_members gm ON gm.group_id = s.with_group_id WHERE s.collection_id = @collection_id
UNION
SELECT tm.user_id FROM pim_shares s JOIN team_members tm ON tm.team_id = s.with_team_id WHERE s.collection_id = @collection_id;

-- name: GetPrefs :many
SELECT * FROM pim_prefs WHERE user_id = $1;

-- name: UpsertPrefs :exec
INSERT INTO pim_prefs (collection_id, user_id, name, color, sort_order, hidden)
VALUES (@collection_id, @user_id, @name, @color, sqlc.narg(sort_order), @hidden)
ON CONFLICT (collection_id, user_id) DO UPDATE SET name = excluded.name, color = excluded.color,
    sort_order = excluded.sort_order, hidden = excluded.hidden;

-- name: InboxPut :one
INSERT INTO pim_inbox (user_id, uri, etag, data, method, uid) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id, uri) DO UPDATE SET etag = excluded.etag, data = excluded.data, method = excluded.method, created_at = now()
RETURNING *;

-- name: InboxList :many
SELECT * FROM pim_inbox WHERE user_id = $1 ORDER BY created_at, id;

-- name: InboxGet :one
SELECT * FROM pim_inbox WHERE user_id = $1 AND uri = $2;

-- name: InboxDelete :exec
DELETE FROM pim_inbox WHERE user_id = $1 AND uri = $2;

-- name: InboxTrim :execrows
DELETE FROM pim_inbox WHERE created_at < $1;

-- name: ObjectsWithUID :many
-- Every copy of an event a user holds, in any calendar they own (the
-- organizer's and the attendees' copies share the UID).
SELECT o.* FROM pim_objects o JOIN pim_collections c ON c.id = o.collection_id
WHERE c.owner_id = $1 AND c.kind = 'calendar' AND o.uid = $2;

-- name: SetAlarm :exec
INSERT INTO pim_alarms (object_id, user_id, fire_at, occurrence, action) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (object_id, user_id) DO UPDATE SET fire_at = excluded.fire_at, occurrence = excluded.occurrence, action = excluded.action;

-- name: ClearAlarms :exec
DELETE FROM pim_alarms WHERE object_id = $1;

-- name: ClearAlarm :exec
DELETE FROM pim_alarms WHERE object_id = $1 AND user_id = $2;

-- name: AlarmsOf :many
SELECT * FROM pim_alarms WHERE object_id = $1;

-- name: UserByEmail :one
-- A local person by their address, for scheduling (organizer, attendee).
-- Not a guest: they have no calendar here, and are invited by mail.
SELECT id, username, display_name, email FROM users WHERE lower(email) = lower($1) AND kind = 'user' AND disabled_at IS NULL LIMIT 1;

-- name: UsersByNativeMailbox :many
-- The people whose own (native) Hearth Mail mailbox has this address,
-- for scheduling: an invitation to it is theirs, and their events'
-- organizer is it (pim.User.Mailbox). More than one row is a mistake in
-- the setup, and then the address is nobody's (as for the mail channel).
-- The index mail_accounts_native_address finds it.
SELECT u.id, m.username::text AS stored FROM mail_accounts m JOIN users u ON u.id = m.user_id
WHERE m.native AND lower(m.username) = lower(@address::text) AND u.kind = 'user' AND u.disabled_at IS NULL;

-- name: SetUserTimezone :exec
UPDATE users SET timezone = $2 WHERE id = $1;

-- name: ReadableCollections :many
-- The calendars and address books a person reads, their own and those
-- shared with them (directly, through a group or a team), never a
-- subscription, each with its name as they see it and the zone their
-- days are counted in (theirs, else the collection's): the content index's
-- areas (internal/index/pimsrc), asked on every search. A UNION of index
-- scans (the owner's unique index; pim_shares_user, _group, _team).
SELECT r.id, r.kind, r.owner_id, coalesce(nullif(p.name, ''), r.name)::text AS name,
    r.timezone, (SELECT u.timezone FROM users u WHERE u.id = @user_id)::text AS user_zone
FROM (
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM pim_collections c WHERE c.owner_id = @user_id
    UNION
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM pim_shares s JOIN pim_collections c ON c.id = s.collection_id
    WHERE s.with_user_id = @user_id
    UNION
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM group_members gm JOIN pim_shares s ON s.with_group_id = gm.group_id
    JOIN pim_collections c ON c.id = s.collection_id WHERE gm.user_id = @user_id
    UNION
    SELECT c.id, c.kind, c.owner_id, c.name, c.timezone FROM team_members tm JOIN pim_shares s ON s.with_team_id = tm.team_id
    JOIN pim_collections c ON c.id = s.collection_id WHERE tm.user_id = @user_id
) r
LEFT JOIN pim_prefs p ON p.collection_id = r.id AND p.user_id = @user_id
WHERE r.kind <> 'subscription';

-- name: ObjectBriefs :many
-- What a search hit shows of each object, without its text (a contact's
-- photo can make it megabytes), and whether an event
-- or task is marked private or confidential (its CLASS line; cards are
-- not read for it).
SELECT id, collection_id, uri, component, title, first_start, modified_at,
    (component IN ('VEVENT', 'VTODO') AND data ~* '\nCLASS:(PRIVATE|CONFIDENTIAL)')::boolean AS private,
    -- An event's own start line (after its VTIMEZONE's): when it starts,
    -- since first_start is widened for range queries.
    (CASE WHEN component = 'VEVENT' THEN coalesce(substring(data from '\nBEGIN:VEVENT\r?\n(?:.*?\n)?(DTSTART[^\r\n]*)\r?\n'), '') ELSE '' END)::text AS dtstart
FROM pim_objects WHERE id = ANY(@ids::bigint[]);

-- name: IndexedCollections :many
-- Every calendar and address book the content index holds (not
-- subscriptions), with its change number.
SELECT id, sync_token FROM pim_collections WHERE kind <> 'subscription' ORDER BY id;

-- name: SetTaskSections :exec
UPDATE pim_collections SET task_sections = @sections::text[] WHERE id = @id;

-- name: AddTaskSection :exec
UPDATE pim_collections SET task_sections = array_append(task_sections, @name::text)
WHERE id = @id AND NOT (task_sections @> ARRAY[@name::text]);

-- name: TaskPrefs :one
SELECT * FROM task_prefs WHERE user_id = $1;

-- name: EnsureTaskPrefs :exec
INSERT INTO task_prefs (user_id) VALUES ($1) ON CONFLICT DO NOTHING;

-- name: LockTaskPrefs :one
SELECT * FROM task_prefs WHERE user_id = $1 FOR UPDATE;

-- name: SetTaskInbox :exec
UPDATE task_prefs SET inbox_id = @inbox_id, inbox_made = true WHERE user_id = @user_id;

-- name: SetTaskDefaultList :exec
UPDATE task_prefs SET default_list = sqlc.narg(default_list) WHERE user_id = @user_id;

-- name: OwnTaskListNamed :many
SELECT * FROM pim_collections
WHERE owner_id = @owner_id AND kind = 'calendar' AND components @> ARRAY['VTODO']::text[] AND lower(name) = lower(@name::text)
ORDER BY id LIMIT 1;

-- name: CountOwnEventCalendars :one
SELECT count(*) FROM pim_collections WHERE owner_id = $1 AND kind = 'calendar' AND components @> ARRAY['VEVENT']::text[];

-- name: CardsNamingAddresses :many
-- Cards in these address books whose search text holds any of these
-- addresses (lower case, as the search text is): the candidates for "is
-- this sender in my contacts" (internal/pim addresses.go, which then reads
-- each card's EMAIL lines exactly; a note that quotes an address is no
-- contact). Only the candidates' text is read, never every card's: a
-- card's photo can make it megabytes. One pass over the books' rows
-- (pim_objects' collection_id index), a few substring checks per row.
SELECT o.collection_id, o.uri, o.data FROM pim_objects o
WHERE o.collection_id = ANY(@collection_ids::bigint[]) AND o.component = 'VCARD'
  AND EXISTS (SELECT 1 FROM unnest(@addresses::text[]) a WHERE strpos(o.search_text, a) > 0)
ORDER BY o.collection_id, o.id;

-- name: CardsMatchingText :many
-- Cards in these address books whose search text holds the words typed
-- (lower case), those where a word starts with them first (a name's
-- word, an address): the candidates for recipient suggestions, at most
-- lim, read exactly afterwards (internal/pim addresses.go). strpos, not
-- LIKE: what a person types is never a pattern.
SELECT o.collection_id, o.uri, o.data FROM pim_objects o
WHERE o.collection_id = ANY(@collection_ids::bigint[]) AND o.component = 'VCARD'
  AND strpos(o.search_text, @query::text) > 0
ORDER BY (strpos(' ' || o.search_text, ' ' || @query::text) > 0) DESC, lower(o.title), o.id
LIMIT @lim;
