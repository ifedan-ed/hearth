-- +goose Up
-- A Talk meeting's lobby (internal/talk lobby.go): told, the organiser was
-- notified that this visitor waits. Asked at every knock, as whoever could
-- let them in may leave the call while they wait; kept so that the
-- organiser hears of it once.
ALTER TABLE talk_meeting_waits ADD COLUMN told boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE talk_meeting_waits DROP COLUMN told;
