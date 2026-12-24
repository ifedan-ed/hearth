-- +goose Up
-- The mail server refused the booker's address for good: said once to the
-- booking's owner, and beside the booking.
ALTER TABLE appt_bookings ADD COLUMN mail_refused boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE appt_bookings DROP COLUMN mail_refused;
