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
SELECT DISTINCT lower(split_part(username, '@', 2))::text AS domain FROM mail_accounts WHERE native;

-- name: ProvisionedByRemote :many
-- The mailboxes Hearth made (internal/mailprov) among these server ids:
-- a member's, or a deleted member's kept until delete_at.
SELECT remote_id, user_id, address, delete_at FROM mail_provisioned WHERE remote_id = ANY(@remote_ids::text[]);
