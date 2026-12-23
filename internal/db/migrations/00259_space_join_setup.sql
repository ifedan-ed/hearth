-- +goose Up
-- Spaces (internal/spaces): people asking to join a space they were given
-- a link to (join.go), and what a template added to a space (uses.go).

-- One row per person and space: a request waiting for the space's
-- managers, or (declined_at set) one they declined, kept so that asking
-- again soon tells them nothing new. Approving deletes the row.
CREATE TABLE space_join_requests (
    space_id    bigint NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    asked_at    timestamptz NOT NULL DEFAULT now(),
    declined_at timestamptz,
    PRIMARY KEY (space_id, user_id)
);
CREATE INDEX space_join_requests_user ON space_join_requests (user_id);

-- The lists, wiki pages and home page a template (a "use") made, so that
-- running it again finds them under whatever name they have now. kind:
-- list (target_id: tbl_tables), page or home (space_pages). No foreign
-- key on target_id, which is of two tables: a part whose list or page is
-- gone counts as missing. major: the home page's version as the template
-- published it; a later one was edited by a person.
CREATE TABLE space_use_parts (
    space_id  bigint NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    use       text NOT NULL,
    kind      text NOT NULL CHECK (kind IN ('list', 'page', 'home')),
    part      text NOT NULL,
    target_id bigint NOT NULL,
    major     integer NOT NULL DEFAULT 0,
    PRIMARY KEY (space_id, use, kind, part)
);

-- +goose Down
DROP TABLE space_use_parts, space_join_requests;
