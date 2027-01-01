-- +goose Up
-- The key an app keeps on its phone from one person's sign-in to the next,
-- as its SHA-256: a registration with the same key comes from the same
-- phone, and takes its push token over from whoever was signed in there
-- (internal/push mayTake). Empty for an app that sends none.
SET LOCAL lock_timeout = '5s';
ALTER TABLE push_devices ADD COLUMN phone_key bytea;

-- +goose Down
ALTER TABLE push_devices DROP COLUMN phone_key;
