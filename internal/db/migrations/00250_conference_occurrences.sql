-- +goose Up
-- Null for every existing link. A new delegated meeting can be created
-- before the calendar hook supplies its times. Revision zero is local only.
ALTER TABLE talk_meetings
    ADD COLUMN conference_provider text,
    ADD COLUMN conference_connection_id text,
    ADD COLUMN conference_revision bigint;

-- One coalescing command per occurrence. A change supersedes unsent work,
-- but never drops an in-flight create or its receipt. No foreign key to
-- the invitation, connection or member: retirement must survive all three.
-- The title and times stay solely on the invitation. A grant is never
-- copied here, even if it is removed before cleanup is possible. The
-- receipt's revision names the most recent external schedule change.
-- The invitation also versions local changes to expiry and admission.
CREATE TABLE conference_occurrences (
    meeting_id bigint PRIMARY KEY,
    owner_id bigint NOT NULL,
    provider text NOT NULL CHECK (provider IN ('google_meet', 'zoom', 'teams')),
    connection_id text NOT NULL CHECK (octet_length(connection_id) = 43),
    external_id text NOT NULL DEFAULT gen_random_uuid()::text,
    revision bigint NOT NULL CHECK (revision > 0),
    applied_revision bigint NOT NULL DEFAULT 0,
    remote_id text NOT NULL DEFAULT '' CHECK (octet_length(remote_id) <= 2048),
    guest_sealed bytea,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'running', 'ready', 'uncertain', 'failed', 'retired')),
    generation bigint NOT NULL DEFAULT 0,
    attempts integer NOT NULL DEFAULT 0,
    retired boolean NOT NULL DEFAULT false,
    due_at timestamptz DEFAULT now(),
    completed_at timestamptz,
    CHECK (guest_sealed IS NULL OR (NOT retired AND remote_id <> '' AND applied_revision > 0)),
    CHECK (state <> 'ready' OR (guest_sealed IS NOT NULL AND applied_revision = revision)),
    CHECK (completed_at IS NULL OR (retired AND due_at IS NULL))
);
CREATE INDEX conference_occurrences_due ON conference_occurrences (due_at, meeting_id)
    WHERE due_at IS NOT NULL;
CREATE INDEX conference_occurrences_completed ON conference_occurrences (completed_at)
    WHERE completed_at IS NOT NULL;

-- Version only real changes. An old release updating title or dates also
-- runs this trigger. A disconnected grant must never prevent cancellation.
-- +goose StatementBegin
CREATE FUNCTION conference_version() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    prior bigint := 0;
BEGIN
    IF NEW.conference_provider IS NULL OR NEW.conference_connection_id IS NULL
       OR NEW.plugnmeet_connection_id IS NOT NULL OR NEW.plugnmeet_room_id IS NOT NULL THEN
        RAISE EXCEPTION 'invalid meeting connection' USING ERRCODE = '23514';
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NOT EXISTS (
            SELECT 1 FROM conference_connections c JOIN users u ON u.id = c.user_id
            WHERE c.id = NEW.conference_connection_id AND c.provider = NEW.conference_provider
              AND c.user_id = NEW.owner_id AND c.status = 'ready'
              AND u.kind = 'user' AND u.disabled_at IS NULL
        ) THEN
            RAISE EXCEPTION 'meeting connection unavailable' USING ERRCODE = '23514';
        END IF;
    ELSE
        IF OLD.owner_id IS DISTINCT FROM NEW.owner_id
           OR OLD.conference_provider IS DISTINCT FROM NEW.conference_provider
           OR OLD.conference_connection_id IS DISTINCT FROM NEW.conference_connection_id
           OR OLD.id IS DISTINCT FROM NEW.id THEN
            RAISE EXCEPTION 'meeting connection cannot change' USING ERRCODE = '23514';
        END IF;
        prior := OLD.conference_revision;
        IF (OLD.title, OLD.starts_at, OLD.ends_at, OLD.expires_at, OLD.ended_at, OLD.room_id, OLD.invitees, OLD.open_door)
           IS NOT DISTINCT FROM
           (NEW.title, NEW.starts_at, NEW.ends_at, NEW.expires_at, NEW.ended_at, NEW.room_id, NEW.invitees, NEW.open_door) THEN
            NEW.conference_revision := prior;
            RETURN NEW;
        END IF;
    END IF;
    IF NEW.ended_at IS NOT NULL OR NEW.room_id IS NULL THEN
        NEW.conference_revision := CASE WHEN prior = 0 THEN 0 ELSE prior + 1 END;
    ELSIF prior = 0 AND NEW.ends_at IS NULL AND NEW.expires_at IS NULL THEN
        NEW.conference_revision := 0;
    ELSIF NEW.ends_at IS NULL OR NEW.expires_at IS NULL OR NEW.ends_at <= NEW.starts_at
          OR NOT isfinite(NEW.starts_at) OR NOT isfinite(NEW.ends_at) OR NOT isfinite(NEW.expires_at) THEN
        RAISE EXCEPTION 'a meeting needs finite times' USING ERRCODE = '23514';
    ELSE
        NEW.conference_revision := prior + 1;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER conference_insert BEFORE INSERT ON talk_meetings
    FOR EACH ROW WHEN (NEW.conference_provider IS NOT NULL OR NEW.conference_connection_id IS NOT NULL
                     OR NEW.conference_revision IS NOT NULL)
    EXECUTE FUNCTION conference_version();
CREATE TRIGGER conference_update BEFORE UPDATE ON talk_meetings
    FOR EACH ROW WHEN (OLD.conference_provider IS NOT NULL OR NEW.conference_provider IS NOT NULL
                     OR NEW.conference_connection_id IS NOT NULL OR NEW.conference_revision IS NOT NULL)
    EXECUTE FUNCTION conference_version();

-- The outbox changes in the very same transaction as the reservation.
-- A newer version waits for an outstanding receipt. An unknown create
-- stays parked across edits, including a change to the meeting time.
-- +goose StatementBegin
CREATE FUNCTION conference_enqueue() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target bigint;
    version bigint;
    closing boolean;
BEGIN
    IF TG_OP = 'DELETE' THEN
        target := OLD.id;
        version := OLD.conference_revision + 1;
        closing := true;
    ELSE
        target := NEW.id;
        version := NEW.conference_revision;
        closing := NEW.ended_at IS NOT NULL OR NEW.room_id IS NULL;
        IF version = 1 AND NOT closing THEN
            INSERT INTO conference_occurrences (meeting_id, owner_id, provider, connection_id, revision)
            VALUES (target, NEW.owner_id, NEW.conference_provider, NEW.conference_connection_id, version);
            RETURN NULL;
        END IF;
    END IF;
    UPDATE conference_occurrences o
    SET revision = version, retired = closing, attempts = 0,
        guest_sealed = CASE WHEN NOT closing THEN o.guest_sealed END,
        state = CASE
            WHEN o.state = 'running' THEN o.state
            WHEN o.state = 'uncertain' AND (NOT closing OR o.remote_id = '') THEN o.state
            ELSE 'pending' END,
        due_at = CASE
            -- Do not let an edit bypass an active lease or Retry-After.
            WHEN o.state IN ('running','pending') THEN o.due_at
            WHEN o.state = 'uncertain' AND NOT closing THEN o.due_at
            WHEN o.state = 'uncertain' AND o.remote_id = '' THEN NULL
            ELSE now() END,
        completed_at = CASE WHEN closing AND o.state = 'uncertain' AND o.remote_id = '' THEN now() END
    WHERE o.meeting_id = target AND NOT o.retired;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER conference_schedule AFTER INSERT ON talk_meetings
    FOR EACH ROW WHEN (NEW.conference_revision > 0)
    EXECUTE FUNCTION conference_enqueue();
-- Changing the local deadline or guest list invalidates joins already
-- in progress, without sending a PATCH or invalidating an outstanding
-- provider receipt. In particular Zoom won't reschedule a started call.
CREATE TRIGGER conference_revise AFTER UPDATE ON talk_meetings
    FOR EACH ROW WHEN (NEW.conference_revision > 0
        AND OLD.conference_revision IS DISTINCT FROM NEW.conference_revision
        AND (OLD.title, OLD.starts_at, OLD.ends_at, OLD.ended_at, OLD.room_id)
        IS DISTINCT FROM (NEW.title, NEW.starts_at, NEW.ends_at, NEW.ended_at, NEW.room_id))
    EXECUTE FUNCTION conference_enqueue();
CREATE TRIGGER conference_remove AFTER DELETE ON talk_meetings
    FOR EACH ROW WHEN (OLD.conference_revision > 0)
    EXECUTE FUNCTION conference_enqueue();

-- +goose Down
DROP TRIGGER conference_remove ON talk_meetings;
DROP TRIGGER conference_revise ON talk_meetings;
DROP TRIGGER conference_schedule ON talk_meetings;
DROP FUNCTION conference_enqueue();
DROP TRIGGER conference_update ON talk_meetings;
DROP TRIGGER conference_insert ON talk_meetings;
DROP FUNCTION conference_version();
DROP TABLE conference_occurrences;
ALTER TABLE talk_meetings
    DROP COLUMN conference_provider,
    DROP COLUMN conference_connection_id,
    DROP COLUMN conference_revision;
