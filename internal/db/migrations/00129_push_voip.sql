-- +goose Up
-- A phone's push token is of one kind: `alert`, the ordinary
-- notifications (Hearth's app), or `voip`, calls that ring a closed app
-- (Hearth Talk: Apple's PushKit token, sent to APNs with the VoIP topic;
-- on Android the Talk app's FCM token, sent high-priority data messages).
-- Every token registered so far is an alert one.
ALTER TABLE push_devices ADD COLUMN kind text NOT NULL DEFAULT 'alert' CHECK (kind IN ('alert', 'voip'));
DROP INDEX push_devices_user;
CREATE INDEX push_devices_user ON push_devices (user_id, kind);

-- +goose Down
DROP INDEX push_devices_user;
CREATE INDEX push_devices_user ON push_devices (user_id);
ALTER TABLE push_devices DROP COLUMN kind;
