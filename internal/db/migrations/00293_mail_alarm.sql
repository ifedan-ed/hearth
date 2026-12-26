-- +goose Up
-- The alarm for when Hearth Mail stops (internal/mailadmin alarm.go):
-- whether administrators are told, and what the watch last saw, so an
-- outage is told once when it begins and once when it is over, whichever
-- instance looks. One row, made at the first look; none means on. A new
-- table: the previous release neither reads nor writes it.
CREATE TABLE mail_alarm (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled    boolean NOT NULL DEFAULT true,
    -- The troubles seen (since when, told or not) and how long the queue
    -- usually is.
    state      jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(state) = 'object'),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE mail_alarm;
