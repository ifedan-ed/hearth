-- +goose Up
-- Pages the Copilot makes in a chat (make_page, edit_page): interactive
-- HTML (a quiz, a calculator, a simulation, a chart a person can play
-- with), kept with the chat as pictures are, never in Files before the
-- person saves one. A page is shown only in a sandboxed frame from its own
-- route (internal/httpapi copilot_pages.go): an opaque origin, its script
-- allowed, no network. An edit is a new row (the old one stays, as a
-- message is never overwritten); from_id is the page it was made from.
CREATE TABLE copilot_pages (
    id         bigserial PRIMARY KEY,
    chat_id    bigint NOT NULL REFERENCES copilot_chats (id) ON DELETE CASCADE,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key        text NOT NULL UNIQUE,
    title      text NOT NULL DEFAULT '',
    -- The whole HTML document, as served.
    html       text NOT NULL,
    from_id    bigint REFERENCES copilot_pages (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copilot_pages_chat ON copilot_pages (chat_id);
CREATE INDEX copilot_pages_user ON copilot_pages (user_id);

-- +goose Down
DROP TABLE copilot_pages;
