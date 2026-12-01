-- +goose Up
-- Talk: files, voice messages and media in a chat, and the chat's details
-- that list them (docs/plans/talk.md, section 4b). A message that carries
-- something is marked here by its sender's device, with which of the
-- details' sections lists it (media: pictures and videos; file: files,
-- sealed or shared from Files; voice: voice messages), so those sections
-- page through the marked messages only. The server learns that a message
-- carries something of that kind, never what (the bytes and their key are
-- sealed); it saw the attachment's upload and size already.
CREATE TABLE talk_media (
    room_id bigint NOT NULL,
    seq     bigint NOT NULL,
    kind    text NOT NULL CHECK (kind IN ('media', 'file', 'voice')),
    PRIMARY KEY (room_id, seq),
    FOREIGN KEY (room_id, seq) REFERENCES talk_messages (room_id, seq) ON DELETE CASCADE
);
CREATE INDEX talk_media_kind ON talk_media (room_id, kind, seq);

-- Attachments up to 25 MiB of content (26 MiB sealed): pictures from a
-- phone, short videos, documents and voice messages. Larger files go
-- through Files (uploaded to the person's Talk folder and shared).
ALTER TABLE talk_attachments DROP CONSTRAINT talk_attachments_data_check;
ALTER TABLE talk_attachments ADD CONSTRAINT talk_attachments_data_check CHECK (length(data) <= 27262976);

-- A person's favourite chats, listed first (their own choice, kept per
-- member).
ALTER TABLE talk_members ADD COLUMN favourite boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE talk_members DROP COLUMN favourite;
ALTER TABLE talk_attachments DROP CONSTRAINT talk_attachments_data_check;
ALTER TABLE talk_attachments ADD CONSTRAINT talk_attachments_data_check CHECK (length(data) <= 8388608);
DROP TABLE talk_media;
