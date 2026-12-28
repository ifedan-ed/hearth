-- +goose Up
-- A host's moderation of a Talk call (internal/talk moderation.go).
-- Expand only. A call with no row here is one nobody moderated: everyone
-- may use everything.

-- mic, camera, screen: whether those who do not host the call may use
-- them. version moves on with every change, so whoever carries one out in
-- LiveKit sees that a newer one came meanwhile.
CREATE TABLE talk_call_rules (
    call_id bigint PRIMARY KEY REFERENCES talk_calls (id) ON DELETE CASCADE,
    mic     boolean NOT NULL DEFAULT true,
    camera  boolean NOT NULL DEFAULT true,
    screen  boolean NOT NULL DEFAULT true,
    version bigint NOT NULL DEFAULT 1
);

-- One person in it (who: a person's id, a meeting guest's negated): what
-- they may use although the call's others may not, and whether a host
-- removed them from it.
CREATE TABLE talk_call_people (
    call_id bigint NOT NULL REFERENCES talk_call_rules (call_id) ON DELETE CASCADE,
    who     bigint NOT NULL,
    mic     boolean NOT NULL DEFAULT false,
    camera  boolean NOT NULL DEFAULT false,
    screen  boolean NOT NULL DEFAULT false,
    removed boolean NOT NULL DEFAULT false,
    PRIMARY KEY (call_id, who)
);

-- +goose Down
DROP TABLE talk_call_people;
DROP TABLE talk_call_rules;
