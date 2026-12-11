-- +goose Up
-- Browsers that receive Hearth's notifications by Web Push (internal/push
-- web.go): one row per browser's push subscription (RFC 8030), with the
-- keys its messages are encrypted to (RFC 8291). Each is bound to the
-- browser session that subscribed (session_id: the session's hashed ID,
-- internal/auth/session), so signing out stops its notifications; a row
-- whose session has ended is dropped when a send finds it, and one the
-- push service calls gone (404, 410) is dropped at once.
CREATE TABLE web_push_subscriptions (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    session_id   text NOT NULL,
    -- The push service's address for this browser (PushSubscription.endpoint).
    endpoint     text NOT NULL UNIQUE,
    -- The browser's P-256 public key and auth secret (base64url), which
    -- each message is encrypted for.
    p256dh       text NOT NULL,
    auth         text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX web_push_subscriptions_user ON web_push_subscriptions (user_id);
CREATE INDEX web_push_subscriptions_session ON web_push_subscriptions (session_id);

-- +goose Down
DROP TABLE web_push_subscriptions;
