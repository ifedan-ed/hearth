-- +goose Up
-- Talk: threads and messages sent later (docs/plans/talk.md, "Threads and
-- send later"; docs/talk-format.md).
--
-- A thread is the replies to one written message, its root. A reply is a
-- written message (kind 1) whose header's reference names the root, so the
-- server knows which thread a reply is in, as it knows a reaction's
-- target, without reading either. Replies are listed in the thread, not
-- in the chat: they count towards the thread's replies and its members'
-- unread, never towards the room's (talk_rooms.msgs).

-- Messages by what they refer to: a thread's replies, the reactions on
-- them. Only rows that refer to something are in it.
CREATE INDEX talk_messages_ref ON talk_messages (room_id, ref, seq) WHERE ref > 0;

-- One row per thread: how many replies it has and the last one's place
-- and time, kept by the send that adds a reply (TalkSend's one statement).
CREATE TABLE talk_threads (
    room_id  bigint NOT NULL,
    root_seq bigint NOT NULL,
    replies  bigint NOT NULL DEFAULT 0,
    last_seq bigint NOT NULL,
    last_at  timestamptz NOT NULL,
    PRIMARY KEY (room_id, root_seq),
    FOREIGN KEY (room_id, root_seq) REFERENCES talk_messages (room_id, seq) ON DELETE CASCADE
);

-- Who is in a thread (its root's writer and everyone who replied): how
-- many replies each has read and been told of. Unread is replies less
-- read_replies; a notification goes once for the replies after
-- notified_replies.
CREATE TABLE talk_thread_members (
    room_id          bigint NOT NULL,
    root_seq         bigint NOT NULL,
    user_id          bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    read_replies     bigint NOT NULL DEFAULT 0,
    notified_replies bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (room_id, root_seq, user_id),
    FOREIGN KEY (room_id, root_seq) REFERENCES talk_threads (room_id, root_seq) ON DELETE CASCADE
);
CREATE INDEX talk_thread_members_user ON talk_thread_members (user_id, room_id);

-- Messages to be sent later: sealed by the sender's device when written,
-- kept here as they are, and put into the room at send_at by the jobs
-- process (talk.release). stale: the room's keys moved on (a member left)
-- before it went, so the sender's device seals it again; nothing is ever
-- sent in keys someone who left still holds.
CREATE TABLE talk_scheduled (
    id         bigserial PRIMARY KEY,
    room_id    bigint NOT NULL REFERENCES talk_rooms (id) ON DELETE CASCADE,
    sender_id  bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    client_id  bytea NOT NULL CHECK (length(client_id) = 16),
    ref        bigint NOT NULL DEFAULT 0,
    gen        integer NOT NULL,
    body       bytea NOT NULL,
    send_at    timestamptz NOT NULL,
    stale      boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (room_id, sender_id, client_id)
);
CREATE INDEX talk_scheduled_sender ON talk_scheduled (sender_id, room_id, send_at);
CREATE INDEX talk_scheduled_due ON talk_scheduled (send_at) WHERE NOT stale;

-- +goose Down
DROP TABLE talk_scheduled;
DROP TABLE talk_thread_members;
DROP TABLE talk_threads;
DROP INDEX talk_messages_ref;
