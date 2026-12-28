-- +goose Up
-- Recordings of Talk's calls while LiveKit's recorder makes them
-- (internal/talk recording.go). Expand only.
--
-- One finished is a row of plugnmeet_recordings (connection "talk"), saved
-- into Files by the job every meeting service's recordings go through. No
-- foreign key to the call, the chat or the meeting: each may be gone
-- before the file is saved, and lookups join what is left.
--
-- chat_id: the chat that gets a message with the video (NULL: a meeting's
-- call). egress_id is empty until the recorder has answered. stopped_at:
-- nobody records by this any more; done: the file is on its way to Files,
-- or there is none.
CREATE TABLE talk_recordings (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    call_id    bigint NOT NULL,
    chat_id    bigint,
    meeting_id bigint,
    owner_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      text NOT NULL,
    egress_id  text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL DEFAULT now(),
    stopped_at timestamptz,
    done       boolean NOT NULL DEFAULT false
);
-- One recording at a time in a call.
CREATE UNIQUE INDEX talk_recordings_on ON talk_recordings (call_id) WHERE stopped_at IS NULL;
CREATE INDEX talk_recordings_open ON talk_recordings (id) WHERE NOT done;
CREATE INDEX talk_recordings_owner ON talk_recordings (owner_id);

-- +goose Down
DROP TABLE talk_recordings;
