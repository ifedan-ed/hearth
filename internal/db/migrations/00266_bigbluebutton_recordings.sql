-- +goose Up
-- The organiser allows recording in a BigBlueButton meeting (off for every
-- meeting so far). The provider room is made with it, so changing it moves
-- the meeting to a new room (TalkMeetingRecording).
ALTER TABLE talk_meetings ADD COLUMN bigbluebutton_recording boolean NOT NULL DEFAULT false;

-- Whose recording a room's is, kept with the room's receipt: a recording
-- is ready long after the meeting ended. No foreign keys: a receipt
-- outlives the organiser and the invitation by design, and a lookup joins
-- both. The recordings themselves are rows of plugnmeet_recordings, whose
-- connection_id tells the services apart.
ALTER TABLE bigbluebutton_cleanup
    ADD COLUMN recording boolean NOT NULL DEFAULT false,
    ADD COLUMN owner_id bigint,
    ADD COLUMN meeting_id bigint;

-- +goose Down
ALTER TABLE bigbluebutton_cleanup DROP COLUMN meeting_id, DROP COLUMN owner_id, DROP COLUMN recording;
ALTER TABLE talk_meetings DROP COLUMN bigbluebutton_recording;
