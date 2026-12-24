-- +goose Up
-- The Meetings page (internal/meetings): a person's coming and past
-- meetings in one list, and for the organiser who came.

-- repeats: the meeting's event is a series. Its starts_at is then only
-- the first time it is held: the times it was held are rows of
-- talk_meeting_times, the coming ones are read from the event.
ALTER TABLE talk_meetings ADD COLUMN repeats boolean NOT NULL DEFAULT false;
-- Only Talk's own meetings may follow a series. A time zone's own rules
-- (VTIMEZONE) in the same text are not the event's.
UPDATE talk_meetings m SET repeats = true
FROM talk_meeting_events b JOIN pim_objects o ON o.id = b.object_id
WHERE b.meeting_id = m.id AND m.ended_at IS NULL AND m.conference_provider IS NULL
  AND o.data ~ 'BEGIN:VEVENT((?!END:VEVENT).)*\n(RRULE|RDATE)[:;]';

-- An organiser's meetings and an invited person's, by time.
CREATE INDEX talk_meetings_owner_start ON talk_meetings (owner_id, starts_at);
CREATE INDEX talk_meetings_invitees ON talk_meetings USING gin (invitees);
-- The first covers the owner's key too.
DROP INDEX talk_meetings_owner;

-- When a meeting was held: once for a single meeting, once for each time
-- people came for one that repeats. seen_at is the last time someone came
-- in, which tells a series' next time from someone coming back.
CREATE TABLE talk_meeting_times (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    meeting_id bigint NOT NULL REFERENCES talk_meetings (id) ON DELETE CASCADE,
    held_at    timestamptz NOT NULL DEFAULT now(),
    seen_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX talk_meeting_times_meeting ON talk_meeting_times (meeting_id, held_at);

-- Who came, for the organiser alone: a Hearth account, or a guest under
-- the name they gave. Nothing of when they left or what they did. It goes
-- with the meeting (talk.MeetingsKept), and an account's rows with it.
CREATE TABLE talk_meeting_people (
    time_id  bigint NOT NULL REFERENCES talk_meeting_times (id) ON DELETE CASCADE,
    user_id  bigint REFERENCES users (id) ON DELETE CASCADE,
    -- The guest's number in the meeting's room, which is deleted before
    -- this row: no foreign key.
    guest_id bigint,
    name     text NOT NULL DEFAULT '',
    CHECK ((user_id IS NULL) <> (guest_id IS NULL))
);
CREATE INDEX talk_meeting_people_time ON talk_meeting_people (time_id);
CREATE UNIQUE INDEX talk_meeting_people_user ON talk_meeting_people (time_id, user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX talk_meeting_people_guest ON talk_meeting_people (time_id, guest_id) WHERE guest_id IS NOT NULL;
CREATE INDEX talk_meeting_people_account ON talk_meeting_people (user_id) WHERE user_id IS NOT NULL;

-- Events that name a link to a known video service (pim.VideoLink, the
-- same list), in their place or description (words, as search reads them)
-- or in a property of its own: few of a calendar's, so the page reads them
-- by this index and never a whole calendar's text.
-- +goose StatementBegin
CREATE FUNCTION hearth_video_event(words text, stored text) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE AS $$
BEGIN
    RETURN (strpos(words, 'https://') > 0 AND words ~*
            'https://[\w.-]*(zoom\.us|meet\.google\.com|teams\.microsoft\.com|teams\.live\.com|webex\.com|whereby\.com|meet\.jit\.si)/')
        OR (strpos(stored, 'https://') > 0 AND stored ~*
            '\n(X-GOOGLE-CONFERENCE|X-MICROSOFT-SKYPETEAMSMEETINGURL|URL)[:;][^\n]*https://[\w.-]*(zoom\.us|meet\.google\.com|teams\.microsoft\.com|teams\.live\.com|webex\.com|whereby\.com|meet\.jit\.si)/');
END
$$;
-- +goose StatementEnd
CREATE INDEX pim_objects_video ON pim_objects (collection_id, first_start)
    WHERE component = 'VEVENT' AND hearth_video_event(search_text, data);

-- +goose Down
DROP INDEX pim_objects_video;
DROP FUNCTION hearth_video_event(text, text);
DROP TABLE talk_meeting_people;
DROP TABLE talk_meeting_times;
CREATE INDEX talk_meetings_owner ON talk_meetings (owner_id);
DROP INDEX talk_meetings_invitees;
DROP INDEX talk_meetings_owner_start;
ALTER TABLE talk_meetings DROP COLUMN repeats;
