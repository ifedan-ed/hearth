-- +goose Up
-- The owner's past bookings, newest first, a page at a time: those that
-- took place come by appt_bookings_owner_booked, the cancelled ones by
-- this one (one branch per index, ApptPastBookings).
CREATE INDEX appt_bookings_owner_cancelled ON appt_bookings (owner_id, starts_at) WHERE status = 'cancelled';

-- +goose Down
DROP INDEX appt_bookings_owner_cancelled;
