-- +goose Up
-- A page describes future bookings. An empty string explicitly means
-- no place or link. NULL is an older booking whose page supplied it.
ALTER TABLE appt_bookings
    ADD COLUMN booked_location text,
    ADD COLUMN booked_link text;

-- +goose Down
ALTER TABLE appt_bookings
    DROP COLUMN booked_location,
    DROP COLUMN booked_link;
