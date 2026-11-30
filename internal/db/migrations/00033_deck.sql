-- +goose Up
-- Deck (internal/deck): boards of stacks of cards, as Nextcloud Deck has
-- them. Everything a board holds carries its board's id, so one lookup
-- decides who may touch it (the API's access middleware).

-- A board. deleted_at: in the trash (undo, then purged after 30 days by
-- deck.purge); archived boards are read-only until unarchived.
CREATE TABLE deck_boards (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 100),
    -- Six hex digits, without '#', as Deck stores it.
    color      text NOT NULL CHECK (color ~ '^[0-9a-f]{6}$'),
    archived   boolean NOT NULL DEFAULT false,
    deleted_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deck_boards_owner ON deck_boards (owner_id);

-- Who else a board is shared with: a person, a group or a team, with
-- Deck's three rights on top of reading.
CREATE TABLE deck_acl (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id   bigint NOT NULL REFERENCES deck_boards (id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('user', 'group', 'team')),
    subject_id bigint NOT NULL,
    can_edit   boolean NOT NULL DEFAULT false,
    can_share  boolean NOT NULL DEFAULT false,
    can_manage boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (board_id, kind, subject_id)
);
CREATE INDEX deck_acl_subject ON deck_acl (kind, subject_id);

-- A board's labels (Deck's tags), each in its colour.
CREATE TABLE deck_labels (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id bigint NOT NULL REFERENCES deck_boards (id) ON DELETE CASCADE,
    title    text NOT NULL CHECK (length(title) BETWEEN 1 AND 100),
    color    text NOT NULL CHECK (color ~ '^[0-9a-f]{6}$')
);
CREATE INDEX deck_labels_board ON deck_labels (board_id);

-- A stack (column). position orders a board's stacks: a float between its
-- neighbours, so a move writes one row (decisions.md, "how Deck is built").
CREATE TABLE deck_stacks (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id   bigint NOT NULL REFERENCES deck_boards (id) ON DELETE CASCADE,
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 100),
    position   double precision NOT NULL,
    deleted_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deck_stacks_board ON deck_stacks (board_id, position);

-- A card. board_id follows stack_id (a card moved to another board takes
-- that board's id), so access is decided from the card's own row.
CREATE TABLE deck_cards (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id    bigint NOT NULL REFERENCES deck_boards (id) ON DELETE CASCADE,
    stack_id    bigint NOT NULL REFERENCES deck_stacks (id) ON DELETE CASCADE,
    title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 255),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 100000),
    position    double precision NOT NULL,
    owner_id    bigint REFERENCES users (id) ON DELETE SET NULL,
    due_at      timestamptz,
    done_at     timestamptz,
    archived    boolean NOT NULL DEFAULT false,
    deleted_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    -- version counts changes, so a tab drops a live event older than what
    -- it already shows.
    version     bigint NOT NULL DEFAULT 1,
    search      tsvector GENERATED ALWAYS AS (to_tsvector('simple', title || ' ' || description)) STORED
);
CREATE INDEX deck_cards_stack ON deck_cards (stack_id, position);
CREATE INDEX deck_cards_board ON deck_cards (board_id);
CREATE INDEX deck_cards_due ON deck_cards (due_at) WHERE due_at IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX deck_cards_search ON deck_cards USING gin (search);

CREATE TABLE deck_card_labels (
    card_id  bigint NOT NULL REFERENCES deck_cards (id) ON DELETE CASCADE,
    label_id bigint NOT NULL REFERENCES deck_labels (id) ON DELETE CASCADE,
    PRIMARY KEY (card_id, label_id)
);
CREATE INDEX deck_card_labels_label ON deck_card_labels (label_id);

-- Who a card is assigned to: people, groups or teams, as Deck allows.
CREATE TABLE deck_assignees (
    card_id    bigint NOT NULL REFERENCES deck_cards (id) ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('user', 'group', 'team')),
    subject_id bigint NOT NULL,
    PRIMARY KEY (card_id, kind, subject_id)
);
CREATE INDEX deck_assignees_subject ON deck_assignees (kind, subject_id);

-- A file from Hearth Files on a card. The file stays where it is; it is
-- read as the person who attached it, for anyone who may read the board
-- (so attaching never copies it). A file that person can no longer read
-- shows as gone.
CREATE TABLE deck_attachments (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    card_id    bigint NOT NULL REFERENCES deck_cards (id) ON DELETE CASCADE,
    file_id    bigint NOT NULL,
    added_by   bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- The name and size when attached, shown even when the file is gone.
    name       text NOT NULL,
    size       bigint NOT NULL,
    mime       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deck_attachments_card ON deck_attachments (card_id);

CREATE TABLE deck_comments (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    card_id    bigint NOT NULL REFERENCES deck_cards (id) ON DELETE CASCADE,
    author_id  bigint REFERENCES users (id) ON DELETE SET NULL,
    body       text NOT NULL CHECK (length(body) BETWEEN 1 AND 10000),
    created_at timestamptz NOT NULL DEFAULT now(),
    edited_at  timestamptz
);
CREATE INDEX deck_comments_card ON deck_comments (card_id, id);

-- What happened on a board and its cards, newest last. details holds the
-- words the entry shows (a title before and after, a stack's name).
CREATE TABLE deck_activity (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    board_id bigint NOT NULL REFERENCES deck_boards (id) ON DELETE CASCADE,
    card_id  bigint REFERENCES deck_cards (id) ON DELETE SET NULL,
    actor_id bigint REFERENCES users (id) ON DELETE SET NULL,
    action   text NOT NULL,
    details  jsonb NOT NULL DEFAULT '{}',
    at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deck_activity_board ON deck_activity (board_id, id);
CREATE INDEX deck_activity_card ON deck_activity (card_id, id) WHERE card_id IS NOT NULL;

-- +goose Down
DROP TABLE deck_activity, deck_comments, deck_attachments, deck_assignees, deck_card_labels, deck_cards, deck_stacks, deck_labels, deck_acl, deck_boards;
