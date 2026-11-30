-- +goose Up
-- Calendars, address books and task lists (phase 2). Everything lives in
-- Postgres as the iCalendar or vCard text a client sent, plus the few
-- columns the server searches by. CalDAV, CardDAV and the web app all go
-- through internal/pim, so one change is seen by every client.

-- A collection: a calendar (events and/or tasks), an address book, or a
-- subscription to a calendar on the web (webcal), read-only and refreshed
-- by the scheduler.
CREATE TABLE pim_collections (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id        bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind            text NOT NULL CHECK (kind IN ('calendar', 'addressbook', 'subscription')),
    -- The last segment of its address (/remote.php/dav/calendars/<user>/<uri>/).
    uri             text NOT NULL CHECK (uri ~ '^[A-Za-z0-9._@-]{1,100}$' AND uri NOT IN ('.', '..', 'inbox', 'outbox')),
    name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    description     text NOT NULL DEFAULT '' CHECK (length(description) <= 2000),
    -- #rrggbb or empty.
    color           text NOT NULL DEFAULT '' CHECK (color = '' OR color ~ '^#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?$'),
    sort_order      int NOT NULL DEFAULT 0,
    -- The calendar's own time zone (IANA id), for floating times and
    -- all-day events in time-range queries; empty: the owner's.
    timezone        text NOT NULL DEFAULT '',
    -- What a calendar holds: VEVENT, VTODO, VJOURNAL. Empty for address books.
    components      text[] NOT NULL DEFAULT '{}',
    -- Grows by one with every change; sync-collection reports changes since.
    sync_token      bigint NOT NULL DEFAULT 1,
    -- Subscriptions: where from, how often, and how the last refresh went.
    source_url      text NOT NULL DEFAULT '',
    refresh_seconds int NOT NULL DEFAULT 0 CHECK (refresh_seconds >= 0),
    refreshed_at    timestamptz,
    refresh_error   text NOT NULL DEFAULT '',
    -- A read-only public address (ICS feed and web page), when published.
    publish_token   text UNIQUE,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, kind, uri),
    CHECK (kind <> 'subscription' OR source_url <> '')
);

-- One resource: a calendar object (one UID, its overrides with it) or one
-- vCard. data is the text as stored; etag changes when data does.
CREATE TABLE pim_objects (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    collection_id bigint NOT NULL REFERENCES pim_collections (id) ON DELETE CASCADE,
    uri           text NOT NULL CHECK (length(uri) BETWEEN 1 AND 255 AND uri !~ '/'),
    uid           text NOT NULL CHECK (length(uid) BETWEEN 1 AND 1000),
    etag          text NOT NULL,
    -- VEVENT, VTODO, VJOURNAL, VFREEBUSY or VCARD.
    component     text NOT NULL,
    data          text NOT NULL,
    size          int NOT NULL,
    -- The span the object covers, all occurrences included (null: open).
    -- A time-range query reads these first, then checks exactly.
    first_start   timestamptz,
    last_end      timestamptz,
    -- What search reads: summary or full name, plus emails, phones, places.
    title         text NOT NULL DEFAULT '',
    search_text   text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    modified_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (collection_id, uri),
    UNIQUE (collection_id, uid)
);
CREATE INDEX pim_objects_range ON pim_objects (collection_id, first_start, last_end);
CREATE INDEX pim_objects_uid ON pim_objects (uid);

-- What changed, for sync-collection: one row per resource per change,
-- the collection's sync_token after the change. Old rows are trimmed by
-- the scheduler; a token older than the oldest row kept is "invalid", and
-- the client syncs from scratch (RFC 6578 3.2).
CREATE TABLE pim_changes (
    collection_id bigint NOT NULL REFERENCES pim_collections (id) ON DELETE CASCADE,
    token         bigint NOT NULL,
    uri           text NOT NULL,
    deleted       boolean NOT NULL,
    changed_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (collection_id, token, uri)
);

-- A collection shared with a person, a group or a team (read or write).
CREATE TABLE pim_shares (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    collection_id bigint NOT NULL REFERENCES pim_collections (id) ON DELETE CASCADE,
    share_type    text NOT NULL CHECK (share_type IN ('user', 'group', 'team')),
    with_user_id  bigint REFERENCES users (id) ON DELETE CASCADE,
    with_group_id bigint REFERENCES groups (id) ON DELETE CASCADE,
    with_team_id  bigint REFERENCES teams (id) ON DELETE CASCADE,
    writable      boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CHECK ((share_type = 'user') = (with_user_id IS NOT NULL)),
    CHECK ((share_type = 'group') = (with_group_id IS NOT NULL)),
    CHECK ((share_type = 'team') = (with_team_id IS NOT NULL))
);
CREATE UNIQUE INDEX pim_shares_one ON pim_shares (collection_id, share_type, coalesce(with_user_id, with_group_id, with_team_id));
CREATE INDEX pim_shares_user ON pim_shares (with_user_id) WHERE with_user_id IS NOT NULL;
CREATE INDEX pim_shares_group ON pim_shares (with_group_id) WHERE with_group_id IS NOT NULL;
CREATE INDEX pim_shares_team ON pim_shares (with_team_id) WHERE with_team_id IS NOT NULL;

-- How one person sees a collection that is not theirs (or theirs): their
-- own colour, name and order, and whether it is hidden from their views.
CREATE TABLE pim_prefs (
    collection_id bigint NOT NULL REFERENCES pim_collections (id) ON DELETE CASCADE,
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name          text NOT NULL DEFAULT '',
    color         text NOT NULL DEFAULT '' CHECK (color = '' OR color ~ '^#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?$'),
    sort_order    int,
    hidden        boolean NOT NULL DEFAULT false,
    PRIMARY KEY (collection_id, user_id)
);

-- Scheduling messages (iTIP, RFC 5546) delivered to a person: an
-- invitation, a reply or a cancellation, as the CalDAV schedule inbox
-- shows them (RFC 6638). Removed when the client deletes them.
CREATE TABLE pim_inbox (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    uri        text NOT NULL,
    etag       text NOT NULL,
    data       text NOT NULL,
    method     text NOT NULL,
    uid        text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, uri)
);

-- The next reminder of each object (VALARM), per person who gets it. One
-- keyed job per object fires at the earliest; it sends what is due and
-- writes the next.
CREATE TABLE pim_alarms (
    object_id  bigint NOT NULL REFERENCES pim_objects (id) ON DELETE CASCADE,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    fire_at    timestamptz NOT NULL,
    -- The occurrence it is for (its start) and how to remind.
    occurrence timestamptz NOT NULL,
    action     text NOT NULL,
    PRIMARY KEY (object_id, user_id)
);
CREATE INDEX pim_alarms_due ON pim_alarms (fire_at);

-- A person's time zone (IANA id): floating times, all-day events and
-- reminders are read in it. Empty: the browser's, or UTC for DAV clients.
ALTER TABLE users ADD COLUMN timezone text NOT NULL DEFAULT '' CHECK (length(timezone) <= 64);

-- +goose Down
ALTER TABLE users DROP COLUMN timezone;
DROP TABLE pim_alarms;
DROP TABLE pim_inbox;
DROP TABLE pim_prefs;
DROP TABLE pim_shares;
DROP TABLE pim_changes;
DROP TABLE pim_objects;
DROP TABLE pim_collections;
