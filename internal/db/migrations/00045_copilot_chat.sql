-- +goose Up
-- The Copilot's chat as a tree (docs/copilot-v2.md, C3 and "S3a as
-- built"): edit-and-resend and regenerate add a branch beside the old one
-- instead of replacing it, every answer is a run with its own model and
-- figures, chats sit in folders, are pinned or archived, and a person's
-- history is searchable. A long chat is rows, never one document: opening
-- it reads the branch shown, and only the part of it on screen.
--
-- The tree has two kinds of nodes:
--   - a question (copilot_messages, role user) follows the run it answers
--     after (parent_run; NULL for the chat's first question). Two
--     questions after the same run are two versions of one message (the
--     person edited it and sent it again);
--   - a run (copilot_runs) is one model's answer to one question: its
--     answers, tool calls and results are the messages with its run_id.
--     Two runs on one question are a regenerated answer, or two models
--     compared (step S3d).
-- The chat row keeps the run being shown (leaf_run); the branch shown is
-- that run, its question, the run that question follows, and so up.

-- Folders for chats, one person's own, nested.
CREATE TABLE copilot_folders (
    id         bigserial PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- The folder it sits in; NULL at the top.
    parent_id  bigint REFERENCES copilot_folders (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (name <> ''),
    -- The person's order among its siblings (lower first; then by name).
    position   integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (user_id, parent_id, name)
);

-- One model's answer to one question.
CREATE TABLE copilot_runs (
    id          bigserial PRIMARY KEY,
    chat_id     bigint NOT NULL REFERENCES copilot_chats (id) ON DELETE CASCADE,
    -- The question it answers (a copilot_messages row with role user).
    prompt_id   bigint NOT NULL,
    model       text NOT NULL,
    -- running; waiting (an action waits for the person); done; stopped
    -- (the person stopped it, or went away: what was written is kept);
    -- failed (the model failed: error says why).
    state       text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'waiting', 'done', 'stopped', 'failed')),
    error       text NOT NULL DEFAULT '',
    -- ms from the person's send to the model's first word, and to the end.
    first_ms    integer,
    took_ms     integer,
    -- Model calls made, and the tokens they cost as the proxy counted them.
    steps       integer NOT NULL DEFAULT 0,
    tokens_in   integer NOT NULL DEFAULT 0,
    tokens_out  integer NOT NULL DEFAULT 0,
    -- What the tokens cost in US dollars at the proxy's prices
    -- (/model/info); NULL when the proxy names no price for the model.
    cost        double precision,
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE INDEX copilot_runs_chat ON copilot_runs (chat_id, id);
CREATE INDEX copilot_runs_prompt ON copilot_runs (prompt_id, id);

ALTER TABLE copilot_messages
    -- Answers, tool calls and tool results: the run they belong to.
    -- NULL on the person's questions.
    ADD COLUMN run_id     bigint REFERENCES copilot_runs (id) ON DELETE CASCADE,
    -- A question: the run it follows (NULL: the chat's first question).
    ADD COLUMN parent_run bigint REFERENCES copilot_runs (id) ON DELETE CASCADE,
    -- A question: the key its sender gave, so a retried send is
    -- recognised and never answered twice. Random (the web app makes
    -- one per send), so unique across everyone.
    ADD COLUMN send_key   text;
ALTER TABLE copilot_runs ADD CONSTRAINT copilot_runs_prompt_fk
    FOREIGN KEY (prompt_id) REFERENCES copilot_messages (id) ON DELETE CASCADE;

ALTER TABLE copilot_actions ADD COLUMN run_id bigint REFERENCES copilot_runs (id) ON DELETE CASCADE;

ALTER TABLE copilot_chats
    ADD COLUMN folder_id  bigint REFERENCES copilot_folders (id) ON DELETE SET NULL,
    ADD COLUMN pinned     boolean NOT NULL DEFAULT false,
    ADD COLUMN archived   boolean NOT NULL DEFAULT false,
    -- The run being shown: the end of the branch on screen.
    ADD COLUMN leaf_run   bigint REFERENCES copilot_runs (id) ON DELETE SET NULL,
    -- The title is still the question's first words (made at the send):
    -- a title model may replace it; a person's rename never is.
    ADD COLUMN title_auto boolean NOT NULL DEFAULT true;

-- The admins' title model: a chat model that names a new chat after its
-- first answer (internal/copilot, titles.go). Empty: chats are named by
-- their first words, as before. Never asked before the first word.
ALTER TABLE ai_settings ADD COLUMN title_model text NOT NULL DEFAULT '';

-- What a person attached to a question: a file in Hearth (picked from
-- Files, or uploaded into their "Copilot uploads" folder, so it is an
-- ordinary file with their quota, versions and trash), as it was read
-- when attached. A draft (message_id NULL) is attached but not yet sent.
CREATE TABLE copilot_attachments (
    id         bigserial PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    message_id bigint REFERENCES copilot_messages (id) ON DELETE CASCADE,
    -- The file (fs_entries.id). No foreign key: the file may be deleted
    -- later, and the chat still says what was attached and keeps the text
    -- the model read.
    file_id    bigint NOT NULL,
    name       text NOT NULL,
    mime       text NOT NULL,
    size       bigint NOT NULL,
    etag       text NOT NULL,
    -- picture: sent to models that see pictures, as a picture; document:
    -- sent as its text.
    kind       text NOT NULL CHECK (kind IN ('picture', 'document')),
    -- A document's text as read when attached (internal/extract).
    body       text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copilot_attachments_message ON copilot_attachments (message_id) WHERE message_id IS NOT NULL;
CREATE INDEX copilot_attachments_drafts ON copilot_attachments (created_at) WHERE message_id IS NULL;

-- The chats as they were: each question becomes a run's prompt, the
-- answers and tool messages up to the next question belong to that run,
-- and each question follows the run before it. One branch per chat, the
-- whole of it shown.
INSERT INTO copilot_runs (chat_id, prompt_id, model, state, first_ms, steps, created_at, finished_at)
SELECT q.chat_id, q.id,
       coalesce((SELECT a.model FROM copilot_messages a WHERE a.chat_id = q.chat_id AND a.role = 'assistant' AND a.id > q.id
                   AND a.id < coalesce(q.next_id, 9223372036854775807) ORDER BY a.id LIMIT 1), ''),
       CASE WHEN EXISTS (SELECT 1 FROM copilot_actions x JOIN copilot_messages a ON a.chat_id = x.chat_id AND a.role = 'assistant'
                           AND a.tool_calls @> jsonb_build_array(jsonb_build_object('id', x.tool_call_id))
                         WHERE x.chat_id = q.chat_id AND x.state = 'pending'
                           AND a.id > q.id AND a.id < coalesce(q.next_id, 9223372036854775807))
            THEN 'waiting' ELSE 'done' END,
       (SELECT a.first_ms FROM copilot_messages a WHERE a.chat_id = q.chat_id AND a.role = 'assistant' AND a.first_ms IS NOT NULL
          AND a.id > q.id AND a.id < coalesce(q.next_id, 9223372036854775807) ORDER BY a.id LIMIT 1),
       (SELECT count(*) FROM copilot_messages a WHERE a.chat_id = q.chat_id AND a.role = 'assistant'
          AND a.id > q.id AND a.id < coalesce(q.next_id, 9223372036854775807)),
       q.created_at, q.created_at
FROM (SELECT m.id, m.chat_id, m.created_at, lead(m.id) OVER (PARTITION BY m.chat_id ORDER BY m.id) AS next_id
      FROM copilot_messages m WHERE m.role = 'user') q;

UPDATE copilot_messages m SET run_id = r.id
FROM (SELECT id, max(id) FILTER (WHERE role = 'user') OVER (PARTITION BY chat_id ORDER BY id) AS prompt
      FROM copilot_messages) t
JOIN copilot_runs r ON r.prompt_id = t.prompt
WHERE m.id = t.id AND m.role <> 'user';

UPDATE copilot_messages m SET parent_run = r.id
FROM (SELECT id, lag(id) OVER (PARTITION BY chat_id ORDER BY id) AS before
      FROM copilot_messages WHERE role = 'user') t
JOIN copilot_runs r ON r.prompt_id = t.before
WHERE m.id = t.id;

UPDATE copilot_actions x SET run_id = a.run_id
FROM copilot_messages a
WHERE a.chat_id = x.chat_id AND a.role = 'assistant' AND a.tool_calls @> jsonb_build_array(jsonb_build_object('id', x.tool_call_id));

UPDATE copilot_chats c SET leaf_run = (SELECT max(r.id) FROM copilot_runs r WHERE r.chat_id = c.id);

-- A person's history, found by its words: their questions and the
-- answers ("simple": no stemming, as Notes and Deck search, so a name,
-- a dose or a code is found as written, in any language). Tool results
-- are left out: they are what was read, not what was said.
CREATE INDEX copilot_messages_words ON copilot_messages USING gin (to_tsvector('simple', content))
    WHERE role IN ('user', 'assistant');
CREATE INDEX copilot_messages_run ON copilot_messages (run_id, id) WHERE run_id IS NOT NULL;
CREATE INDEX copilot_messages_questions ON copilot_messages (chat_id, parent_run) WHERE role = 'user';
CREATE UNIQUE INDEX copilot_messages_send_key ON copilot_messages (send_key) WHERE send_key IS NOT NULL;
CREATE INDEX copilot_chats_list ON copilot_chats (user_id, archived, updated_at DESC, id DESC);
CREATE INDEX copilot_actions_run ON copilot_actions (run_id) WHERE run_id IS NOT NULL;

-- +goose Down
-- Every message stays, in the order it was written: the code before this
-- step reads a chat in id order, so branches made since show one after
-- the other, nothing lost.
DROP INDEX copilot_chats_list;
DROP TABLE copilot_attachments;
ALTER TABLE ai_settings DROP COLUMN title_model;
ALTER TABLE copilot_chats DROP COLUMN folder_id, DROP COLUMN pinned, DROP COLUMN archived, DROP COLUMN leaf_run, DROP COLUMN title_auto;
ALTER TABLE copilot_actions DROP COLUMN run_id;
ALTER TABLE copilot_runs DROP CONSTRAINT copilot_runs_prompt_fk;
DROP INDEX copilot_messages_words;
ALTER TABLE copilot_messages DROP COLUMN run_id, DROP COLUMN parent_run, DROP COLUMN send_key;
DROP TABLE copilot_runs;
DROP TABLE copilot_folders;
