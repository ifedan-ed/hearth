-- +goose Up
-- Phone dial-in to Talk meetings (internal/talk dialin.go; docs/plans/
-- talk-livekit.md, "Phone dial-in"). A caller dials the deployment's
-- number, LiveKit's SIP service puts them in a waiting room of their own,
-- Hearth's dial-in agent asks for the meeting's PIN and Hearth checks it;
-- with the right one the caller knocks in the meeting's lobby as a guest
-- named by the last digits of their number, and is moved into the call
-- once someone lets them in.
--
-- Expand only: three new tables.

-- The deployment's dial-in, set in Administration > Talk: the numbers
-- callers dial ([{"label","number"}], E.164) and the telephone
-- provider's signalling addresses (IPs or CIDRs), the only ones LiveKit's
-- SIP service takes calls from. No numbers: dial-in off. One row.
CREATE TABLE talk_dialin_settings (
    one             boolean PRIMARY KEY DEFAULT true CHECK (one),
    numbers         jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(numbers) = 'array'),
    trunk_addresses text[] NOT NULL DEFAULT '{}',
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- A meeting's PIN, while the meeting is open: deleted with the meeting
-- and when it ends (TalkEndMeetingPin), so an ended meeting's PIN finds
-- nothing and may be given again. Nine digits.
CREATE TABLE talk_meeting_pins (
    meeting_id bigint PRIMARY KEY REFERENCES talk_meetings (id) ON DELETE CASCADE,
    pin        text NOT NULL UNIQUE CHECK (pin ~ '^[0-9]{9}$')
);

-- A phone caller who gave a meeting's PIN: the guest they knock as, the
-- LiveKit identity the SIP service gave them (sip_ and a hash of their
-- number, never the number) and the LiveKit room they wait in until they
-- are moved into the call. Part of the meeting's room: deleted with it.
CREATE TABLE talk_dialins (
    room_id   bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    identity  text NOT NULL CHECK (identity ~ '^sip_[0-9A-Za-z_+.-]{1,64}$'),
    guest_id  bigint NOT NULL REFERENCES talk_guests (id) ON DELETE CASCADE,
    wait_room text NOT NULL CHECK (length(wait_room) <= 200),
    PRIMARY KEY (room_id, identity)
);
CREATE INDEX talk_dialins_guest ON talk_dialins (guest_id);
CREATE INDEX talk_dialins_wait ON talk_dialins (wait_room, identity);

-- +goose Down
DROP TABLE talk_dialin_settings;
DROP TABLE talk_dialins;
DROP TABLE talk_meeting_pins;
