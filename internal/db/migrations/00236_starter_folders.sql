-- +goose Up
-- Folders for new accounts (internal/starterfolders; Administration,
-- Files): the names of the folders made at the top of each new member's
-- files when the account is made. One row; an empty list makes none.
CREATE TABLE starter_folder_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    names      text[] NOT NULL DEFAULT '{Documents,Photos,Music,Videos}',
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO starter_folder_settings DEFAULT VALUES;

-- The accounts whose folders were made: written before the folders, so
-- the making never runs twice for one account and a folder its owner
-- deleted stays deleted. Accounts made before this table get none.
CREATE TABLE starter_folders_made (
    user_id bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    made_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE starter_folders_made;
DROP TABLE starter_folder_settings;
