-- +goose Up
-- The organiser allows recording in a plugNmeet meeting (off for every
-- meeting so far). It is part of the provider room's policy, so changing
-- it moves the meeting to a new room (TalkMeetingRecording).
ALTER TABLE talk_meetings ADD COLUMN plugnmeet_recording boolean NOT NULL DEFAULT false;

-- The meeting a provider room was opened for. A recording finishes after
-- its session, when the meeting may have moved to another room or ended,
-- and still belongs to that meeting. No foreign key: a room row outlives
-- its meeting by design (PlugnmeetForget) and a lookup joins it.
ALTER TABLE plugnmeet_rooms ADD COLUMN meeting_id bigint;

-- A recording the provider finished in one of our rooms, fetched into its
-- organiser's Files and then deleted on the provider. Waiting: not yet
-- saved; saved: in Files (removed says whether the provider still has
-- it); failed: given up after its attempts, left to the provider's own
-- clean-up. due_at is when the job next looks at it (NULL: never again).
-- No download token, address or provider path is kept.
CREATE TABLE plugnmeet_recordings (
    connection_id text NOT NULL,
    record_id text NOT NULL CHECK (octet_length(record_id) BETWEEN 1 AND 256),
    room_id text NOT NULL,
    owner_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    meeting_id bigint REFERENCES talk_meetings (id) ON DELETE SET NULL,
    title text NOT NULL,
    recorded_at timestamptz NOT NULL,
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'saved', 'failed')),
    attempts integer NOT NULL DEFAULT 0,
    due_at timestamptz DEFAULT now(),
    file_id bigint,
    file_name text NOT NULL DEFAULT '',
    removed boolean NOT NULL DEFAULT false,
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (connection_id, record_id)
);
CREATE INDEX plugnmeet_recordings_owner ON plugnmeet_recordings (owner_id);
CREATE INDEX plugnmeet_recordings_meeting ON plugnmeet_recordings (meeting_id) WHERE meeting_id IS NOT NULL;
CREATE INDEX plugnmeet_recordings_due ON plugnmeet_recordings (connection_id, due_at) WHERE due_at IS NOT NULL;

-- +goose Down
DROP TABLE plugnmeet_recordings;
ALTER TABLE plugnmeet_rooms DROP COLUMN meeting_id;
ALTER TABLE talk_meetings DROP COLUMN plugnmeet_recording;
