-- +goose Up
-- A reservation can move twice before its event catches up. Keep the
-- original slot until the calendar write commits. The object ID records
-- the identity seen at reservation time, even if the resource is later
-- deleted and another item is written at its address. It deliberately
-- has no foreign key or cascade. All lookups use the booking's key.
ALTER TABLE appt_bookings
    ADD COLUMN pending_calendar_object_id bigint,
    ADD COLUMN pending_calendar_start timestamptz,
    ADD COLUMN pending_calendar_end timestamptz,
    ADD COLUMN calendar_move_revision bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE appt_bookings
    DROP COLUMN calendar_move_revision,
    DROP COLUMN pending_calendar_end,
    DROP COLUMN pending_calendar_start,
    DROP COLUMN pending_calendar_object_id;
