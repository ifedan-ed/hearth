-- +goose Up
-- Breakout rooms in Talk's calls (internal/talk breakouts.go). A call's
-- host splits it into rooms, each a LiveKit room of its own
-- ("hearth-call-<id>-r<n>"; the main room stays "hearth-call-<id>").
-- What the server keeps is the plan, never anything said in the rooms:
-- how many rooms, whether they are open, when the host's timer ends, and
-- who is placed where. version moves on with every change, so a device
-- that heard "changed" reads the state once and knows it is current.
CREATE TABLE talk_breakouts (
    call_id    bigint PRIMARY KEY REFERENCES talk_calls (id) ON DELETE CASCADE,
    rooms      integer NOT NULL CHECK (rooms BETWEEN 1 AND 50),
    open       boolean NOT NULL,
    ends_at    timestamptz,
    version    bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT now()
);
-- The timer's sweep: open sessions with an end.
CREATE INDEX talk_breakouts_due ON talk_breakouts (ends_at) WHERE open AND ends_at IS NOT NULL;

-- Who is placed in which room: who is the call's identity (a person's id,
-- a meeting guest's id negated), room 0 the main room. Someone with no
-- row (a late joiner) is in the main room until the host places them.
CREATE TABLE talk_breakout_seats (
    call_id bigint NOT NULL REFERENCES talk_breakouts (call_id) ON DELETE CASCADE,
    who     bigint NOT NULL,
    room    integer NOT NULL CHECK (room >= 0),
    PRIMARY KEY (call_id, who)
);

-- +goose Down
DROP TABLE talk_breakout_seats;
DROP TABLE talk_breakouts;
