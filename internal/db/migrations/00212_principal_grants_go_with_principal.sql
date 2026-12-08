-- +goose Up
-- Grants that name a person, a group or a team by kind and id go with
-- them. acl_grants (spaces, libraries, lists, pages) and Deck's deck_acl
-- and deck_assignees name their principal as (kind, id), so no foreign
-- key can follow it: deleting an account (`hearth user delete`, the
-- admin screen, SCIM), a group or a team left its grants behind, naming
-- nobody. A Talk meeting's invitees (talk_meetings.invitees, the people
-- let in without waiting) are ids in an array, the same.
--
-- One trigger function on each of users, groups and teams removes them
-- in the deleting statement's own transaction, whatever deletes the row,
-- and hearth_forget_orphan_grants() removes those left from before
-- (called once below; kept for the test that proves it).
--
-- Talk: an account's chats are handed on or closed as it goes (a
-- BEFORE DELETE trigger, before the cascade takes its memberships): a
-- room it alone owned while others remain gets the member there longest
-- as owner, as a team does (users PromoteSuccessorOwner); a room nobody
-- else is in is deleted with its webhooks (talk_bots cascade), unless a
-- message in it is from someone under a legal hold; every other room
-- counts one member less and makes a new generation before the next
-- message. hearth_forget_orphan_rooms() does the same for rooms left
-- from before: deleted accounts' empty rooms (with their webhooks) and
-- groups left without an owner.
--
-- Left alone on purpose: the audit log and read audit (kept by law and
-- by the chain's hashes), Talk's messages and generations (a held
-- conversation keeps its sender), activities (history; a feed is read
-- by the reader's own id, which is never given again) and a space
-- approval's approvers (removing one would change what an "all"
-- approval needs; the approval is answered or cancelled by the space).
--
-- Expand only: new functions and triggers and a data cleanup; the
-- previous release deletes the same rows (Deck) or never reads them.

-- +goose StatementBegin
CREATE FUNCTION hearth_forget_principal() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    k text := CASE TG_TABLE_NAME WHEN 'users' THEN 'user' WHEN 'groups' THEN 'group' ELSE 'team' END;
BEGIN
    DELETE FROM acl_grants WHERE kind = k AND principal_id = OLD.id;
    IF k = 'team' THEN
        -- A team's admins are granted as a kind of their own.
        DELETE FROM acl_grants WHERE kind = 'team_admins' AND principal_id = OLD.id;
    END IF;
    DELETE FROM deck_acl WHERE kind = k AND subject_id = OLD.id;
    DELETE FROM deck_assignees WHERE kind = k AND subject_id = OLD.id;
    IF k = 'user' THEN
        UPDATE talk_meetings SET invitees = array_remove(invitees, OLD.id) WHERE invitees @> ARRAY[OLD.id];
    END IF;
    RETURN OLD;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER users_forget_grants AFTER DELETE ON users FOR EACH ROW EXECUTE FUNCTION hearth_forget_principal();
CREATE TRIGGER groups_forget_grants AFTER DELETE ON groups FOR EACH ROW EXECUTE FUNCTION hearth_forget_principal();
CREATE TRIGGER teams_forget_grants AFTER DELETE ON teams FOR EACH ROW EXECUTE FUNCTION hearth_forget_principal();

-- +goose StatementBegin
CREATE FUNCTION hearth_forget_orphan_grants() RETURNS void
LANGUAGE sql AS $$
    DELETE FROM acl_grants g WHERE
        (g.kind = 'user' AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = g.principal_id))
     OR (g.kind = 'group' AND NOT EXISTS (SELECT 1 FROM groups x WHERE x.id = g.principal_id))
     OR (g.kind IN ('team', 'team_admins') AND NOT EXISTS (SELECT 1 FROM teams t WHERE t.id = g.principal_id));
    DELETE FROM deck_acl a WHERE
        (a.kind = 'user' AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = a.subject_id))
     OR (a.kind = 'group' AND NOT EXISTS (SELECT 1 FROM groups x WHERE x.id = a.subject_id))
     OR (a.kind = 'team' AND NOT EXISTS (SELECT 1 FROM teams t WHERE t.id = a.subject_id));
    DELETE FROM deck_assignees a WHERE
        (a.kind = 'user' AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = a.subject_id))
     OR (a.kind = 'group' AND NOT EXISTS (SELECT 1 FROM groups x WHERE x.id = a.subject_id))
     OR (a.kind = 'team' AND NOT EXISTS (SELECT 1 FROM teams t WHERE t.id = a.subject_id));
    UPDATE talk_meetings m SET invitees = ARRAY(SELECT i FROM unnest(m.invitees) i WHERE EXISTS (SELECT 1 FROM users u WHERE u.id = i))
    WHERE EXISTS (SELECT 1 FROM unnest(m.invitees) i WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id = i));
$$;
-- +goose StatementEnd

SELECT hearth_forget_orphan_grants();

-- +goose StatementBegin
CREATE FUNCTION hearth_talk_forget_user() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE talk_members m SET role = 'owner'
    FROM (SELECT DISTINCT ON (o.room_id) o.room_id, o.user_id
          FROM talk_members me JOIN talk_members o ON o.room_id = me.room_id AND o.user_id <> OLD.id
          WHERE me.user_id = OLD.id AND me.role = 'owner'
            AND NOT EXISTS (SELECT 1 FROM talk_members x WHERE x.room_id = me.room_id AND x.role = 'owner' AND x.user_id <> OLD.id)
          ORDER BY o.room_id, o.joined_at, o.user_id) heir
    WHERE m.room_id = heir.room_id AND m.user_id = heir.user_id;
    DELETE FROM talk_rooms r USING talk_members me
    WHERE me.user_id = OLD.id AND r.id = me.room_id AND r.kind <> 'meeting'
      AND NOT EXISTS (SELECT 1 FROM talk_members o WHERE o.room_id = r.id AND o.user_id <> OLD.id)
      AND NOT EXISTS (SELECT 1 FROM talk_messages tm JOIN legal_holds h ON h.user_id = tm.sender_id WHERE tm.room_id = r.id);
    UPDATE talk_rooms r SET members = greatest(r.members - 1, 0), rotate = (r.rotate OR NOT r.standard)
    FROM talk_members me WHERE me.user_id = OLD.id AND r.id = me.room_id;
    RETURN OLD;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER users_forget_talk BEFORE DELETE ON users FOR EACH ROW EXECUTE FUNCTION hearth_talk_forget_user();

-- +goose StatementBegin
CREATE FUNCTION hearth_forget_orphan_rooms() RETURNS void
LANGUAGE sql AS $$
    DELETE FROM talk_rooms r WHERE r.kind <> 'meeting'
      AND NOT EXISTS (SELECT 1 FROM talk_members o WHERE o.room_id = r.id)
      AND NOT EXISTS (SELECT 1 FROM talk_messages tm JOIN legal_holds h ON h.user_id = tm.sender_id WHERE tm.room_id = r.id);
    UPDATE talk_members m SET role = 'owner'
    FROM (SELECT DISTINCT ON (o.room_id) o.room_id, o.user_id
          FROM talk_rooms r JOIN talk_members o ON o.room_id = r.id
          WHERE r.kind = 'group' AND NOT EXISTS (SELECT 1 FROM talk_members x WHERE x.room_id = r.id AND x.role = 'owner')
          ORDER BY o.room_id, o.joined_at, o.user_id) heir
    WHERE m.room_id = heir.room_id AND m.user_id = heir.user_id;
    UPDATE talk_rooms r SET members = (SELECT count(*) FROM talk_members m WHERE m.room_id = r.id)
    WHERE r.members <> (SELECT count(*) FROM talk_members m WHERE m.room_id = r.id);
$$;
-- +goose StatementEnd

SELECT hearth_forget_orphan_rooms();

-- +goose Down
DROP TRIGGER users_forget_talk ON users;
DROP FUNCTION hearth_forget_orphan_rooms();
DROP FUNCTION hearth_talk_forget_user();
DROP TRIGGER teams_forget_grants ON teams;
DROP TRIGGER groups_forget_grants ON groups;
DROP TRIGGER users_forget_grants ON users;
DROP FUNCTION hearth_forget_orphan_grants();
DROP FUNCTION hearth_forget_principal();
