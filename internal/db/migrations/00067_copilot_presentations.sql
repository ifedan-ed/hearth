-- +goose Up
-- Presentations the Copilot makes (docs/plans/copilot-decks.md, step P2).
--
-- A presentation is kept with its chat, as figures are: nothing reaches
-- Files before the person saves it (Maintainer, 2026-11-27). The row holds
-- what the job needs to make it, or to make it again after a restart
-- (the request: the subject, the model, the material read as the person
-- when it was asked for), and, once made, the slides as written
-- (internal/slides/compose's state) and the .pptx. While it is being
-- made its live state is in Valkey (a day), so the chat's card follows
-- each slide as it arrives; the row is written when it is done.
CREATE TABLE copilot_presentations (
    id          bigserial PRIMARY KEY,
    chat_id     bigint NOT NULL REFERENCES copilot_chats (id) ON DELETE CASCADE,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- The chat shows it by key: random, unguessable.
    key         text NOT NULL UNIQUE,
    status      text NOT NULL DEFAULT 'building' CHECK (status IN ('building', 'done', 'failed')),
    title       text NOT NULL DEFAULT '',
    theme       text NOT NULL,
    request     jsonb NOT NULL,
    state       jsonb,
    pptx        bytea,
    -- The file it was saved as, once saved (no foreign key: the file may
    -- go).
    saved_file  bigint,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copilot_presentations_chat ON copilot_presentations (chat_id);
CREATE INDEX copilot_presentations_user ON copilot_presentations (user_id);

-- +goose Down
DROP TABLE copilot_presentations;
