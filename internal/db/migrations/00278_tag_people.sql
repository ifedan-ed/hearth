-- Whose a tag is (docs/decisions.md, 2026-12-24, "Tags are for those who
-- can see them"). A tag stays one row for the whole server, so files
-- shared between people carry the same one; who made it, and how they
-- wrote its name, is a row here. Nobody is recorded for the tags made
-- before: they are seen on the files that carry them.

-- +goose Up
CREATE TABLE tag_people (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    tag_id  bigint NOT NULL REFERENCES tags (id) ON DELETE CASCADE ON UPDATE CASCADE,
    name    text NOT NULL,
    PRIMARY KEY (user_id, tag_id)
);
CREATE INDEX tag_people_tag ON tag_people (tag_id);

-- A tag's id says nothing about when it was made: counted up, an old
-- number for a name just typed told that the tag was there before.
-- Up to 2^53, what a browser holds exactly.
ALTER TABLE tags ALTER COLUMN id DROP IDENTITY IF EXISTS;
ALTER TABLE tags ALTER COLUMN id SET DEFAULT (1 + floor(random() * 9007199254740990))::bigint;
ALTER TABLE file_tags DROP CONSTRAINT file_tags_tag_id_fkey;
-- previous-release-safe: the same key as before, now following a changed id; the previous release never changes one
ALTER TABLE file_tags ADD CONSTRAINT file_tags_tag_id_fkey FOREIGN KEY (tag_id) REFERENCES tags (id) ON DELETE CASCADE ON UPDATE CASCADE;
-- +goose StatementBegin
DO $$
DECLARE t record; fresh bigint;
BEGIN
    FOR t IN SELECT id FROM tags LOOP
        fresh := (1 + floor(random() * 9007199254740990))::bigint;
        UPDATE tags SET id = fresh WHERE id = t.id;
        UPDATE office_settings SET watermark_tag_ids = array_replace(watermark_tag_ids, t.id, fresh) WHERE t.id = ANY(watermark_tag_ids);
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE tag_people;
