-- +goose NO TRANSACTION
-- +goose Up
-- Two direct chats between the same two people, one Standard and one
-- Encrypted (Maintainer, 2026-12-09), instead of one per pair. A direct
-- room is unique per (pair, kind): this index holds that, and it is
-- also how the server finds a pair's chats (TalkDirectRooms).
--
-- direct_key stays UNIQUE, and no contract step follows: Note to self's
-- insert names it in ON CONFLICT (direct_key), and the previous
-- release's CreateRoom relies on its unique violation when two people
-- start the pair's chat at once. So the pair's first chat keeps the key
-- "<low>:<high>" and its second, of the other kind, has the kind after
-- it ("<low>:<high>:standard" or ":encrypted"); split_part's first two
-- fields are the pair in both (internal/talk rooms.go).
--
-- CONCURRENTLY, outside a transaction, so sends and new rooms are not
-- held while it builds. A build that failed leaves an invalid index of
-- the name: it is dropped first, so running the file again mends it.
DROP INDEX CONCURRENTLY IF EXISTS talk_rooms_direct_pair_kind;

-- previous-release-safe: the previous release makes a direct room only under a pair's "<low>:<high>" key, which direct_key's own UNIQUE already keeps to one room per pair, and direct rooms are never deleted, so none of its writes can meet a second room of the pair of the same kind
CREATE UNIQUE INDEX CONCURRENTLY talk_rooms_direct_pair_kind ON talk_rooms (split_part(direct_key, ':', 1), split_part(direct_key, ':', 2), standard) WHERE kind = 'direct';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS talk_rooms_direct_pair_kind;
