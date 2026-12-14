-- Folders for new accounts (internal/starterfolders; migration 00236).

-- name: GetStarterFolderSettings :one
SELECT names FROM starter_folder_settings WHERE id;

-- name: SetStarterFolderSettings :exec
INSERT INTO starter_folder_settings (names) VALUES (@names::text[])
ON CONFLICT (id) DO UPDATE SET names = EXCLUDED.names, updated_at = now();

-- name: ClaimStarterFolders :execrows
-- The record that an account's folders are being made: one row the
-- first time, none after, whoever asks again.
INSERT INTO starter_folders_made (user_id) VALUES ($1) ON CONFLICT DO NOTHING;
