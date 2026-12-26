-- Mail administration (internal/mailadmin): which mailboxes on Hearth
-- Mail are Hearth's own, so the admin pages never break them. Nothing
-- of the mail server is copied here; these read Hearth's own rows only.

-- name: NativeOwners :many
-- Hearth members whose own (native) mailbox is one of these addresses
-- (lower case). Native rows are few and partly indexed
-- (mail_accounts_native).
SELECT lower(m.username)::text AS address, u.id AS user_id, u.username, u.display_name
FROM mail_accounts m JOIN users u ON u.id = m.user_id
WHERE m.native AND lower(m.username) = ANY(@addresses::text[]);

-- name: NativeDomains :many
-- The domains Hearth members' own mailboxes are on.
SELECT DISTINCT lower(split_part(username, '@', 2))::text AS domain FROM mail_accounts WHERE native
UNION
SELECT DISTINCT split_part(address, '@', 2)::text AS domain FROM mail_provisioned WHERE user_id IS NOT NULL AND delete_at IS NULL;

-- name: ProvisionedByRemote :many
-- The mailboxes Hearth made or linked (internal/mailprov) among these
-- server ids: a member's (with their name now and the name the address
-- was made for, for the rename offer), or a deleted member's kept until
-- delete_at.
SELECT p.remote_id, p.user_id, p.address, p.delete_at, p.named_for, p.assigned,
       coalesce(u.username, '')::text AS username, coalesce(u.display_name, '')::text AS display_name
FROM mail_provisioned p LEFT JOIN users u ON u.id = p.user_id
WHERE p.remote_id = ANY(@remote_ids::text[]);

-- name: MailAlarm :one
-- The alarm's switch and what its watch last saw. No row: never looked.
SELECT enabled, state FROM mail_alarm WHERE id;

-- name: SetMailAlarm :exec
-- Switched off, what was seen is forgotten: on again, it starts afresh.
INSERT INTO mail_alarm (enabled) VALUES ($1)
ON CONFLICT (id) DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = now(),
    state = CASE WHEN EXCLUDED.enabled THEN mail_alarm.state ELSE '{}' END;

-- name: KeepMailAlarm :exec
-- What the watch saw. Not kept when it was switched off meanwhile.
INSERT INTO mail_alarm (state) VALUES ($1)
ON CONFLICT (id) DO UPDATE SET state = EXCLUDED.state, updated_at = now()
WHERE mail_alarm.enabled;
