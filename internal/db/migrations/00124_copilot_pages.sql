-- +goose Up
-- Pages the Copilot makes in a chat (make_page, edit_page): interactive
-- HTML (a quiz, a calculator, a simulation, a chart a person can play
-- with), kept with the chat as pictures are and delivered as a file in
-- the person's Copilot folder (or the folder they named). A page is shown
-- only sandboxed (internal/htmlpage): an opaque origin, its script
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
    -- The file it was delivered as (Maintainer, 2026-12-02: a deliverable
    -- lands in Files), and that file's version, so an edit is written as
    -- the file's next version only over the version it wrote. No foreign
    -- key: the person may move or delete the file.
    file_id    bigint,
    file_etag  text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX copilot_pages_chat ON copilot_pages (chat_id);
CREATE INDEX copilot_pages_user ON copilot_pages (user_id);

-- +goose Down
DROP TABLE copilot_pages;
