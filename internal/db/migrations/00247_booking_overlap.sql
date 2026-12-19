-- +goose Up
-- Free times are checked both on the public page and under the owner's
-- booking lock. Seek by end time from the window's start so
-- years of past appointments stay out of an upcoming window. Calendar
-- edits can extend an event across days, so a fixed lookback is unsafe.
CREATE INDEX appt_bookings_booked_end ON appt_bookings
    (owner_id, ends_at, starts_at) INCLUDE (id, page_id) WHERE status = 'booked';

-- +goose Down
DROP INDEX appt_bookings_booked_end;
