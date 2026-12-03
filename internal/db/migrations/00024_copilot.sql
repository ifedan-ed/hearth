-- +goose Up
-- The Copilot (internal/copilot) and the settings it shares with the
-- Office editor's assistant: one model, one place.
--
-- ai_settings: the admins' switches and the default chat model. The model
-- is one LiteLLM model name with mode "chat"; the Office editor's
-- assistant uses it too (its own model column goes, below), so the two
-- cannot drift apart.
CREATE TABLE ai_settings (
    id              boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- The Copilot for everyone (not guests).
    copilot_enabled boolean NOT NULL DEFAULT true,
    -- The assistant inside the Office editor (Hearth Assistant).
    office_enabled  boolean NOT NULL DEFAULT false,
    model           text NOT NULL DEFAULT 'ds-deepseek-v4.1-flash',
    updated_at      timestamptz NOT NULL DEFAULT now()
);
-- Office's switch and model carry over: an admin who had the editor's
-- assistant on keeps it, with the model they chose.
INSERT INTO ai_settings (office_enabled, model)
SELECT ai_enabled, COALESCE(NULLIF(ai_model, ''), 'ds-deepseek-v4.1-flash') FROM office_settings WHERE id;
INSERT INTO ai_settings DEFAULT VALUES ON CONFLICT (id) DO NOTHING;
ALTER TABLE office_settings DROP COLUMN ai_enabled, DROP COLUMN ai_model;

-- A person's own model; 'instance' means the admins'. No row: the admins'.
CREATE TABLE user_copilot (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    model      text NOT NULL DEFAULT 'instance',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- A conversation. Only its owner reads or writes it; share_token, when
-- set, lets any signed-in person read it (never write).
CREATE TABLE copilot_chats (
    id          bigserial PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title       text NOT NULL,
    share_token text UNIQUE,
    -- A turn in progress holds the chat until then (one turn at a time,
    -- on any instance); a crashed turn's hold lapses.
    busy_until  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copilot_chats_user ON copilot_chats (user_id, updated_at DESC);

-- Every message, as the model saw it: the person's words, the model's
-- answers and tool calls (with its reasoning), and tool results.
CREATE TABLE copilot_messages (
    id           bigserial PRIMARY KEY,
    chat_id      bigint NOT NULL REFERENCES copilot_chats (id) ON DELETE CASCADE,
    role         text NOT NULL CHECK (role IN ('user', 'assistant', 'tool')),
    content      text NOT NULL DEFAULT '',
    reasoning    text NOT NULL DEFAULT '',
    -- [{id, name, args}] on an assistant message that called tools.
    tool_calls   jsonb NOT NULL DEFAULT '[]',
    tool_call_id text NOT NULL DEFAULT '',
    tool_name    text NOT NULL DEFAULT '',
    -- A tool result's outcome as the person sees it ("3 found").
    note         text NOT NULL DEFAULT '',
    -- The model that wrote an assistant message, and how long its first
    -- word took (ms from the person's send).
    model        text NOT NULL DEFAULT '',
    first_ms     integer,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copilot_messages_chat ON copilot_messages (chat_id, id);

-- The sources a chat cites, numbered once per chat: [3] stays the same
-- source for the whole conversation (another app's citation registry).
CREATE TABLE copilot_sources (
    chat_id bigint NOT NULL REFERENCES copilot_chats (id) ON DELETE CASCADE,
    n       integer NOT NULL,
    -- file, folder, mail, event, contact, task, page, item
    kind    text NOT NULL,
    -- What it is within its kind (a file id, "account:email", ...).
    ref     text NOT NULL,
    title   text NOT NULL,
    -- Where it opens in Hearth's web app.
    link    text NOT NULL,
    detail  text NOT NULL DEFAULT '',
    PRIMARY KEY (chat_id, n),
    UNIQUE (chat_id, kind, ref)
);

-- Actions the model proposed, waiting for the person's yes or no.
CREATE TABLE copilot_actions (
    id           bigserial PRIMARY KEY,
    chat_id      bigint NOT NULL REFERENCES copilot_chats (id) ON DELETE CASCADE,
    tool_call_id text NOT NULL,
    tool         text NOT NULL,
    -- The arguments as checked and completed by the tool.
    args         jsonb NOT NULL,
    -- What the person is asked to confirm, and its lines (label, value).
    summary      text NOT NULL,
    fields       jsonb NOT NULL DEFAULT '[]',
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'declined', 'failed')),
    -- After it ran: what it says, and where the result opens.
    result       text NOT NULL DEFAULT '',
    link         text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    decided_at   timestamptz
);
CREATE INDEX copilot_actions_chat ON copilot_actions (chat_id, id);

-- +goose Down
DROP TABLE copilot_actions;
DROP TABLE copilot_sources;
DROP TABLE copilot_messages;
DROP TABLE copilot_chats;
DROP TABLE user_copilot;
ALTER TABLE office_settings ADD COLUMN ai_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_model text NOT NULL DEFAULT '';
UPDATE office_settings SET ai_enabled = a.office_enabled, ai_model = a.model FROM ai_settings a WHERE office_settings.id;
DROP TABLE ai_settings;
