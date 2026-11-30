-- +goose Up
-- Which of Hearth's sign-in designs the signed-out pages are drawn in
-- (Theming, "Sign-in design"; web/src/screens/signin): the split with
-- the product collage (the default), the card, or the photo.
ALTER TABLE theming ADD COLUMN signin_design text NOT NULL DEFAULT 'split'
    CHECK (signin_design IN ('split', 'card', 'photo'));
-- The measurement of the background photo behind the signed-out pages'
-- text (00038) is gone with its use: no text stands on a picture or a
-- tinted ground in any design, so there is nothing to measure.
ALTER TABLE theming DROP COLUMN signin_backdrop;

-- +goose Down
ALTER TABLE theming ADD COLUMN signin_backdrop jsonb;
ALTER TABLE theming DROP COLUMN signin_design;
