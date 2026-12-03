-- +goose Up
-- What a signing request's text field takes (internal/fieldrules): set by
-- the sender, written into the PDF with the field, checked when the
-- signer signs. NULL: any text.
ALTER TABLE sign_fields ADD COLUMN rules jsonb CHECK (rules IS NULL OR jsonb_typeof(rules) = 'object');

-- +goose Down
ALTER TABLE sign_fields DROP COLUMN rules;
