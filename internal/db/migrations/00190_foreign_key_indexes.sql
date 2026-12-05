-- +goose Up
-- An index under every foreign key that had none (AGENTS.md, "The
-- database": every foreign key has an index whose first column is its
-- column). 58 of the 323 foreign keys had slipped past that rule since
-- migration 53 added the first seven; internal/db's
-- TestForeignKeysHaveIndexes now fails the build for the next one.
--
-- Why it matters: when a row of the table a key points at is deleted,
-- Postgres looks in the pointing table for the rows to remove or clear,
-- once per deleted row and per key. Without an index that look reads the
-- whole pointing table. Removing an account ran 38 such whole-table reads
-- (activities, file_versions and note_pages the large ones); removing a
-- file read scan_findings whole (docs/performance.md, "The database,
-- second pass").
--
-- A column that may be empty gets a partial index (only the rows that
-- point somewhere): the key's own lookup is `column = value`, which such
-- an index answers, and the rows with nothing in the column cost nothing.
--
-- Plain CREATE INDEX (writes to the one table wait while its index is
-- built, reads do not): every one of these tables is small on live (the
-- largest, activities, 16,000 rows), so each build takes milliseconds.


-- Pointing at acl_scopes.
CREATE INDEX space_libraries_scope_id ON space_libraries (scope_id) WHERE scope_id IS NOT NULL;
CREATE INDEX space_pages_scope_id ON space_pages (scope_id) WHERE scope_id IS NOT NULL;
CREATE INDEX spaces_scope_id ON spaces (scope_id);

-- Pointing at app_passwords.
CREATE INDEX sync_devices_app_password_id ON sync_devices (app_password_id) WHERE app_password_id IS NOT NULL;

-- Pointing at copilot_folders.
CREATE INDEX copilot_chats_folder_id ON copilot_chats (folder_id) WHERE folder_id IS NOT NULL;
CREATE INDEX copilot_folders_parent_id ON copilot_folders (parent_id) WHERE parent_id IS NOT NULL;

-- Pointing at copilot_pages.
CREATE INDEX copilot_pages_from_id ON copilot_pages (from_id) WHERE from_id IS NOT NULL;

-- Pointing at copilot_runs.
CREATE INDEX copilot_chats_leaf_run ON copilot_chats (leaf_run) WHERE leaf_run IS NOT NULL;

-- Pointing at fs_entries.
CREATE INDEX scan_findings_file_id ON scan_findings (file_id);

-- Pointing at ref_collections.
CREATE INDEX ref_collections_parent_id ON ref_collections (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX typst_bibliographies_collection_id ON typst_bibliographies (collection_id) WHERE collection_id IS NOT NULL;

-- Pointing at ref_libraries.
CREATE INDEX ref_notes_library_id ON ref_notes (library_id);
CREATE INDEX typst_bibliographies_library_id ON typst_bibliographies (library_id);

-- Pointing at sign_signers.
CREATE INDEX sign_events_signer_id ON sign_events (signer_id) WHERE signer_id IS NOT NULL;
CREATE INDEX sign_fields_signer_id ON sign_fields (signer_id);

-- Pointing at space_libraries.
CREATE INDEX space_alerts_library_id ON space_alerts (library_id) WHERE library_id IS NOT NULL;

-- Pointing at space_pages.
CREATE INDEX spaces_home_page_id ON spaces (home_page_id) WHERE home_page_id IS NOT NULL;

-- Pointing at spaces.
CREATE INDEX space_approvals_space_id ON space_approvals (space_id);

-- Pointing at sync_devices.
CREATE INDEX sync_device_tokens_device_id ON sync_device_tokens (device_id);

-- Pointing at tbl_tables.
CREATE INDEX space_alerts_list_id ON space_alerts (list_id) WHERE list_id IS NOT NULL;

-- Pointing at users.
CREATE INDEX activities_actor_id ON activities (actor_id) WHERE actor_id IS NOT NULL;
CREATE INDEX appt_bookings_owner_id ON appt_bookings (owner_id);
CREATE INDEX backup_runs_by_user ON backup_runs (by_user) WHERE by_user IS NOT NULL;
CREATE INDEX copilot_attachments_user_id ON copilot_attachments (user_id);
CREATE INDEX crypt_folders_set_by ON crypt_folders (set_by) WHERE set_by IS NOT NULL;
CREATE INDEX crypt_metadata_updated_by ON crypt_metadata (updated_by) WHERE updated_by IS NOT NULL;
CREATE INDEX deck_activity_actor_id ON deck_activity (actor_id) WHERE actor_id IS NOT NULL;
CREATE INDEX deck_attachments_added_by ON deck_attachments (added_by);
CREATE INDEX deck_cards_owner_id ON deck_cards (owner_id) WHERE owner_id IS NOT NULL;
CREATE INDEX deck_comments_author_id ON deck_comments (author_id) WHERE author_id IS NOT NULL;
CREATE INDEX external_mounts_owner_id ON external_mounts (owner_id) WHERE owner_id IS NOT NULL;
CREATE INDEX file_comments_author_id ON file_comments (author_id) WHERE author_id IS NOT NULL;
CREATE INDEX file_versions_author_id ON file_versions (author_id) WHERE author_id IS NOT NULL;
CREATE INDEX note_pages_updated_by ON note_pages (updated_by) WHERE updated_by IS NOT NULL;
CREATE INDEX note_placements_added_by ON note_placements (added_by) WHERE added_by IS NOT NULL;
CREATE INDEX pim_alarms_user_id ON pim_alarms (user_id);
CREATE INDEX pim_prefs_user_id ON pim_prefs (user_id);
CREATE INDEX ref_files_added_by ON ref_files (added_by) WHERE added_by IS NOT NULL;
CREATE INDEX ref_items_created_by ON ref_items (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX ref_notes_created_by ON ref_notes (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX remote_shares_user_id ON remote_shares (user_id);
CREATE INDEX scan_findings_dismissed_by ON scan_findings (dismissed_by) WHERE dismissed_by IS NOT NULL;
CREATE INDEX share_mounts_user_id ON share_mounts (user_id);
CREATE INDEX signing_certs_user_id ON signing_certs (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX space_alerts_user_id ON space_alerts (user_id);
CREATE INDEX space_approval_responses_user_id ON space_approval_responses (user_id);
CREATE INDEX space_approvals_requested_by ON space_approvals (requested_by) WHERE requested_by IS NOT NULL;
CREATE INDEX space_doc_meta_checked_out_by ON space_doc_meta (checked_out_by) WHERE checked_out_by IS NOT NULL;
CREATE INDEX space_pages_created_by ON space_pages (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX space_pages_deleted_by ON space_pages (deleted_by) WHERE deleted_by IS NOT NULL;
CREATE INDEX space_pages_modified_by ON space_pages (modified_by) WHERE modified_by IS NOT NULL;
CREATE INDEX space_pages_published_by ON space_pages (published_by) WHERE published_by IS NOT NULL;
CREATE INDEX space_page_versions_author_id ON space_page_versions (author_id) WHERE author_id IS NOT NULL;
CREATE INDEX spaces_created_by ON spaces (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX teams_created_by ON teams (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX trash_items_deleted_by ON trash_items (deleted_by) WHERE deleted_by IS NOT NULL;
CREATE INDEX typst_bibliographies_user_id ON typst_bibliographies (user_id);
CREATE INDEX users_created_by ON users (created_by) WHERE created_by IS NOT NULL;

-- +goose Down
DROP INDEX space_libraries_scope_id;
DROP INDEX space_pages_scope_id;
DROP INDEX spaces_scope_id;
DROP INDEX sync_devices_app_password_id;
DROP INDEX copilot_chats_folder_id;
DROP INDEX copilot_folders_parent_id;
DROP INDEX copilot_pages_from_id;
DROP INDEX copilot_chats_leaf_run;
DROP INDEX scan_findings_file_id;
DROP INDEX ref_collections_parent_id;
DROP INDEX typst_bibliographies_collection_id;
DROP INDEX ref_notes_library_id;
DROP INDEX typst_bibliographies_library_id;
DROP INDEX sign_events_signer_id;
DROP INDEX sign_fields_signer_id;
DROP INDEX space_alerts_library_id;
DROP INDEX spaces_home_page_id;
DROP INDEX space_approvals_space_id;
DROP INDEX sync_device_tokens_device_id;
DROP INDEX space_alerts_list_id;
DROP INDEX activities_actor_id;
DROP INDEX appt_bookings_owner_id;
DROP INDEX backup_runs_by_user;
DROP INDEX copilot_attachments_user_id;
DROP INDEX crypt_folders_set_by;
DROP INDEX crypt_metadata_updated_by;
DROP INDEX deck_activity_actor_id;
DROP INDEX deck_attachments_added_by;
DROP INDEX deck_cards_owner_id;
DROP INDEX deck_comments_author_id;
DROP INDEX external_mounts_owner_id;
DROP INDEX file_comments_author_id;
DROP INDEX file_versions_author_id;
DROP INDEX note_pages_updated_by;
DROP INDEX note_placements_added_by;
DROP INDEX pim_alarms_user_id;
DROP INDEX pim_prefs_user_id;
DROP INDEX ref_files_added_by;
DROP INDEX ref_items_created_by;
DROP INDEX ref_notes_created_by;
DROP INDEX remote_shares_user_id;
DROP INDEX scan_findings_dismissed_by;
DROP INDEX share_mounts_user_id;
DROP INDEX signing_certs_user_id;
DROP INDEX space_alerts_user_id;
DROP INDEX space_approval_responses_user_id;
DROP INDEX space_approvals_requested_by;
DROP INDEX space_doc_meta_checked_out_by;
DROP INDEX space_pages_created_by;
DROP INDEX space_pages_deleted_by;
DROP INDEX space_pages_modified_by;
DROP INDEX space_pages_published_by;
DROP INDEX space_page_versions_author_id;
DROP INDEX spaces_created_by;
DROP INDEX teams_created_by;
DROP INDEX trash_items_deleted_by;
DROP INDEX typst_bibliographies_user_id;
DROP INDEX users_created_by;
