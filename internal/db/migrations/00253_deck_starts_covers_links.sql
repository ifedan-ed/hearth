-- +goose Up
-- Deck (internal/deck): a card's start date beside its due date, a
-- picture among its attachments chosen as its cover, links between
-- cards (on any boards), and each person's notifications per board.

-- start_at: when the work starts (the tile and Calendar show the span to
-- due_at). cover_id: one of the card's own attachments; taking the
-- attachment off the card takes the cover away with it.
ALTER TABLE deck_cards
    ADD COLUMN start_at timestamptz,
    ADD COLUMN cover_id bigint REFERENCES deck_attachments (id) ON DELETE SET NULL;
CREATE INDEX deck_cards_cover ON deck_cards (cover_id) WHERE cover_id IS NOT NULL;

-- A link between two cards, shown on both. Stored once, the smaller id
-- first, so a pair cannot be linked twice either way round.
CREATE TABLE deck_card_links (
    card_id    bigint NOT NULL REFERENCES deck_cards (id) ON DELETE CASCADE,
    other_id   bigint NOT NULL REFERENCES deck_cards (id) ON DELETE CASCADE,
    added_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (card_id, other_id),
    CHECK (card_id < other_id)
);
CREATE INDEX deck_card_links_other ON deck_card_links (other_id);
CREATE INDEX deck_card_links_added_by ON deck_card_links (added_by) WHERE added_by IS NOT NULL;

-- What a person is told about one board: all (its activity too), mine
-- (mentions, assignments and their cards' due dates: the default, when
-- there is no row) or none.
CREATE TABLE deck_board_prefs (
    board_id bigint NOT NULL REFERENCES deck_boards (id) ON DELETE CASCADE,
    user_id  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    notify   text NOT NULL CHECK (notify IN ('all', 'mine', 'none')),
    PRIMARY KEY (board_id, user_id)
);
CREATE INDEX deck_board_prefs_user ON deck_board_prefs (user_id);

-- +goose Down
DROP TABLE deck_board_prefs, deck_card_links;
ALTER TABLE deck_cards DROP COLUMN cover_id, DROP COLUMN start_at;
