-- +goose Up
-- What lies behind the signed-out pages' own text (the instance's name,
-- the slogan, the legal links) on the admins' background photo: the
-- brightest and darkest of it per region and per form factor, measured
-- from the photo when it or the text changes (internal/theming,
-- backdrop.go). The stylesheet picks white or dark text, and a scrim
-- where neither reads, from it on every page. The value carries a key
-- of everything it was measured from, so a value for another photo or
-- another name is never applied. NULL: nothing measured (no photo, or
-- not yet), which draws the safe scrim.
ALTER TABLE theming ADD COLUMN signin_backdrop jsonb;

-- +goose Down
ALTER TABLE theming DROP COLUMN signin_backdrop;
