-- +goose Up
-- Messages a person removed for themselves ("Delete for me", internal/talk
-- remove.go): not given to them again on any device; everyone else keeps
-- them, and nothing leaves the server. A row goes with its message, so
-- with the room, and with the person.
CREATE TABLE talk_removed (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    room_id bigint NOT NULL,
    seq     bigint NOT NULL,
    PRIMARY KEY (user_id, room_id, seq),
    FOREIGN KEY (room_id, seq) REFERENCES talk_messages (room_id, seq) ON DELETE CASCADE
);

-- Who removed a message (a send that refers to it is not theirs either).
CREATE INDEX talk_removed_message ON talk_removed (room_id, seq);

-- +goose Down
DROP TABLE talk_removed;
