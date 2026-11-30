-- +goose Up
-- Talk's calls (docs/plans/talk.md, section 6; step T11). A call is one
-- LiveKit room ("hearth-call-<id>") for one Talk room at a time. Its key
-- never comes here: the starter's device seals it into a notice in the
-- room (start_seq), and a new key after someone is removed goes in another
-- (key_seq). What the server keeps is what LiveKit sees anyway: who is in
-- the call now (people, from LiveKit's webhooks), who was in it (joined)
-- and when it started, was answered and ended.
CREATE TABLE talk_calls (
    id          bigserial PRIMARY KEY,
    room_id     bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    start_seq   bigint NOT NULL,
    key_seq     bigint NOT NULL,
    started_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    video       boolean NOT NULL,
    started_at  timestamptz NOT NULL DEFAULT now(),
    answered_at timestamptz,
    ended_at    timestamptz,
    people      bigint[] NOT NULL DEFAULT '{}',
    joined      bigint[] NOT NULL DEFAULT '{}',
    UNIQUE (room_id, start_seq)
);
-- One call going on per room: a second "start" joins the first.
CREATE UNIQUE INDEX talk_calls_live ON talk_calls (room_id) WHERE ended_at IS NULL;
CREATE INDEX talk_calls_started_by ON talk_calls (started_by);

-- +goose Down
DROP TABLE talk_calls;
