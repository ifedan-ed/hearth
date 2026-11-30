-- +goose Up
-- The reader's Auto theme (Maintainer, 2026-11-29: "yes, follow"): the
-- reading column follows Hearth's own light or dark, and is everyone's
-- default. Rows keep what they hold: a stored Light, Sepia or Dark was
-- saved with the account and stays the person's choice; people with no
-- row read in Auto from the default in internal/reader.
ALTER TABLE user_reader DROP CONSTRAINT user_reader_theme_check;
ALTER TABLE user_reader
    ADD CONSTRAINT user_reader_theme_check CHECK (theme IN ('auto', 'light', 'sepia', 'dark')),
    ALTER COLUMN theme SET DEFAULT 'auto';

-- +goose Down
UPDATE user_reader SET theme = 'light' WHERE theme = 'auto';
ALTER TABLE user_reader DROP CONSTRAINT user_reader_theme_check;
ALTER TABLE user_reader
    ADD CONSTRAINT user_reader_theme_check CHECK (theme IN ('light', 'sepia', 'dark')),
    ALTER COLUMN theme SET DEFAULT 'light';
