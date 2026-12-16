-- +goose Up
-- A third kind of push token: `chat`, Hearth Talk's own notifications of
-- new messages on an iPhone (APNs alert pushes to Talk's bundle, beside
-- its VoIP token for calls). On Android Talk has one FCM token, kept as
-- `voip`, which carries both its calls and its messages as data messages.
-- Wider than before: what the previous release writes still fits.
ALTER TABLE push_devices DROP CONSTRAINT push_devices_kind_check;
-- previous-release-safe: a widened CHECK: every kind the previous release writes ('alert', 'voip') still fits
ALTER TABLE push_devices ADD CONSTRAINT push_devices_kind_check CHECK (kind IN ('alert', 'voip', 'chat'));

-- +goose Down
DELETE FROM push_devices WHERE kind = 'chat';
ALTER TABLE push_devices DROP CONSTRAINT push_devices_kind_check;
ALTER TABLE push_devices ADD CONSTRAINT push_devices_kind_check CHECK (kind IN ('alert', 'voip'));
