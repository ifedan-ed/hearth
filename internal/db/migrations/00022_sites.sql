-- +goose Up
-- Sites (phase 4, docs/sites.md): team and communication sites, hubs,
-- pages, news and wiki, document libraries, lists, permissions and
-- approvals.

-- A permission scope: the grants that decide who reads, edits or runs
-- something. Every site has one; a library, list, page or item gets its
-- own only when an owner breaks inheritance.
CREATE TABLE site_scopes (
    id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site_id bigint NOT NULL
);
CREATE INDEX site_scopes_site ON site_scopes (site_id);

-- One grant: a level (1 read, 2 edit, 3 full control) to someone.
-- kind: user, group, team, team_admins (a team's owners and admins), or
-- everyone (every account but guests; principal_id 0).
CREATE TABLE site_grants (
    scope_id     bigint NOT NULL REFERENCES site_scopes (id) ON DELETE CASCADE,
    kind         text NOT NULL CHECK (kind IN ('user', 'group', 'team', 'team_admins', 'everyone')),
    principal_id bigint NOT NULL,
    level        smallint NOT NULL CHECK (level BETWEEN 1 AND 3),
    PRIMARY KEY (scope_id, kind, principal_id),
    CHECK ((kind = 'everyone') = (principal_id = 0))
);
CREATE INDEX site_grants_principal ON site_grants (kind, principal_id);

CREATE TABLE sites (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- A team site belongs to its team, one each, and goes with it.
    team_id        bigint UNIQUE REFERENCES teams (id) ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('team', 'communication')),
    template       text NOT NULL,
    slug           text NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    title          text NOT NULL CHECK (length(title) BETWEEN 1 AND 100 AND title = btrim(title)),
    description    text NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
    scope_id       bigint NOT NULL REFERENCES site_scopes (id),
    is_hub         boolean NOT NULL DEFAULT false,
    hub_id         bigint REFERENCES sites (id) ON DELETE SET NULL,
    -- Owners edit these links; [{title, url}].
    nav            jsonb NOT NULL DEFAULT '[]',
    page_approval  boolean NOT NULL DEFAULT false,
    home_page_id   bigint,
    created_by     bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (hub_id IS NULL OR hub_id <> id)
);
CREATE UNIQUE INDEX sites_slug ON sites (slug);
CREATE INDEX sites_hub ON sites (hub_id) WHERE hub_id IS NOT NULL;
CREATE INDEX sites_title_trgm ON sites USING gin (lower(title) gin_trgm_ops);
ALTER TABLE site_scopes ADD FOREIGN KEY (site_id) REFERENCES sites (id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;

-- Pages: kind page, news or wiki. content and title are the latest saved
-- version (what editors see); pub_* the latest published one (what
-- readers see), NULL until first published.
CREATE TABLE site_pages (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site_id       bigint NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('page', 'news', 'wiki')),
    parent_id     bigint REFERENCES site_pages (id) ON DELETE CASCADE,
    slug          text NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,80}$'),
    title         text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    content       jsonb NOT NULL DEFAULT '{"blocks":[]}',
    -- draft: never published or changed since; pending: waiting for
    -- approval; published: content is what readers see.
    state         text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'pending', 'published')),
    major         int NOT NULL DEFAULT 0,
    minor         int NOT NULL DEFAULT 1,
    pub_title     text,
    pub_content   jsonb,
    published_at  timestamptz,
    published_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    -- Plain text of the published content, for search and news teasers.
    pub_text      text NOT NULL DEFAULT '',
    draft_text    text NOT NULL DEFAULT '',
    scope_id      bigint REFERENCES site_scopes (id) ON DELETE SET NULL,
    created_by    bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    modified_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    modified_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (site_id, slug)
);
CREATE INDEX site_pages_news ON site_pages (published_at DESC) WHERE kind = 'news' AND pub_content IS NOT NULL;
CREATE INDEX site_pages_parent ON site_pages (parent_id) WHERE parent_id IS NOT NULL;
ALTER TABLE sites ADD FOREIGN KEY (home_page_id) REFERENCES site_pages (id) ON DELETE SET NULL;

CREATE TABLE site_page_versions (
    page_id    bigint NOT NULL REFERENCES site_pages (id) ON DELETE CASCADE,
    major      int NOT NULL,
    minor      int NOT NULL,
    title      text NOT NULL,
    content    jsonb NOT NULL,
    published  boolean NOT NULL,
    author_id  bigint REFERENCES users (id) ON DELETE SET NULL,
    comment    text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (page_id, major, minor)
);

-- Document libraries: storage key 'lib:<id>' in internal/files.
CREATE TABLE site_libraries (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site_id          bigint NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
    title            text NOT NULL CHECK (length(title) BETWEEN 1 AND 100 AND title = btrim(title) AND position('/' in title) = 0),
    description      text NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
    scope_id         bigint REFERENCES site_scopes (id) ON DELETE SET NULL,
    require_checkout boolean NOT NULL DEFAULT false,
    content_approval boolean NOT NULL DEFAULT false,
    show_in_files    boolean NOT NULL DEFAULT true,
    retention_days   int CHECK (retention_days IS NULL OR retention_days BETWEEN 1 AND 36500),
    hold             boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX site_libraries_site ON site_libraries (site_id);
CREATE UNIQUE INDEX site_libraries_title ON site_libraries (site_id, lower(title));

-- Lists. item_read/item_edit 'own': people (below full control) read or
-- edit only the items they made. allow_submit: anyone who reads the list
-- may add items (a form).
CREATE TABLE site_lists (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site_id          bigint NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
    title            text NOT NULL CHECK (length(title) BETWEEN 1 AND 100 AND title = btrim(title)),
    description      text NOT NULL DEFAULT '' CHECK (length(description) <= 1000),
    template         text NOT NULL DEFAULT 'custom',
    scope_id         bigint REFERENCES site_scopes (id) ON DELETE SET NULL,
    item_read        text NOT NULL DEFAULT 'all' CHECK (item_read IN ('all', 'own')),
    item_edit        text NOT NULL DEFAULT 'all' CHECK (item_edit IN ('all', 'own')),
    allow_submit     boolean NOT NULL DEFAULT false,
    content_approval boolean NOT NULL DEFAULT false,
    -- {intro, thanks, columns: [keys]}
    form             jsonb NOT NULL DEFAULT '{}',
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX site_lists_site ON site_lists (site_id);
CREATE UNIQUE INDEX site_lists_title ON site_lists (site_id, lower(title));

-- Columns of a list or a library. key is the stable name values are kept
-- under; settings holds what the kind needs (choices, decimals, lookup
-- list, formula...).
CREATE TABLE site_columns (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    list_id    bigint REFERENCES site_lists (id) ON DELETE CASCADE,
    library_id bigint REFERENCES site_libraries (id) ON DELETE CASCADE,
    key        text NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{0,40}$'),
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 100 AND title = btrim(title)),
    kind       text NOT NULL,
    required   boolean NOT NULL DEFAULT false,
    settings   jsonb NOT NULL DEFAULT '{}',
    position   int NOT NULL DEFAULT 0,
    CHECK ((list_id IS NULL) <> (library_id IS NULL))
);
CREATE UNIQUE INDEX site_columns_list_key ON site_columns (list_id, key) WHERE list_id IS NOT NULL;
CREATE UNIQUE INDEX site_columns_library_key ON site_columns (library_id, key) WHERE library_id IS NOT NULL;

-- Views of a list or a library. filters: [{column, op, value}] (all must
-- hold); sort: [{column, desc}].
CREATE TABLE site_views (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    list_id    bigint REFERENCES site_lists (id) ON DELETE CASCADE,
    library_id bigint REFERENCES site_libraries (id) ON DELETE CASCADE,
    title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 100 AND title = btrim(title)),
    columns    text[] NOT NULL DEFAULT '{}',
    filters    jsonb NOT NULL DEFAULT '[]',
    sort       jsonb NOT NULL DEFAULT '[]',
    group_by   text NOT NULL DEFAULT '',
    is_default boolean NOT NULL DEFAULT false,
    position   int NOT NULL DEFAULT 0,
    CHECK ((list_id IS NULL) <> (library_id IS NULL))
);
CREATE INDEX site_views_list ON site_views (list_id) WHERE list_id IS NOT NULL;
CREATE INDEX site_views_library ON site_views (library_id) WHERE library_id IS NOT NULL;

CREATE TABLE site_list_items (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    list_id     bigint NOT NULL REFERENCES site_lists (id) ON DELETE CASCADE,
    data      jsonb NOT NULL DEFAULT '{}',
    scope_id    bigint REFERENCES site_scopes (id) ON DELETE SET NULL,
    version     int NOT NULL DEFAULT 1,
    -- NULL: the list has no content approval (or it was made before).
    approval    text CHECK (approval IN ('pending', 'approved', 'rejected')),
    -- The values readers see while a change waits for approval.
    approved_values jsonb,
    created_by  bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    modified_by bigint REFERENCES users (id) ON DELETE SET NULL,
    modified_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX site_list_items_list ON site_list_items (list_id, id);
CREATE INDEX site_list_items_values ON site_list_items USING gin (data jsonb_path_ops);

CREATE TABLE site_list_item_versions (
    item_id     bigint NOT NULL REFERENCES site_list_items (id) ON DELETE CASCADE,
    version     int NOT NULL,
    data      jsonb NOT NULL,
    modified_by bigint REFERENCES users (id) ON DELETE SET NULL,
    modified_at timestamptz NOT NULL,
    PRIMARY KEY (item_id, version)
);

-- A library file's columns, check-out, approval and hold, by file id (so
-- they follow a rename or move within the library).
CREATE TABLE site_doc_meta (
    file_id          bigint PRIMARY KEY REFERENCES fs_entries (id) ON DELETE CASCADE,
    library_id       bigint NOT NULL REFERENCES site_libraries (id) ON DELETE CASCADE,
    data           jsonb NOT NULL DEFAULT '{}',
    added_at         timestamptz NOT NULL DEFAULT now(),
    checked_out_by   bigint REFERENCES users (id) ON DELETE SET NULL,
    checked_out_at   timestamptz,
    checkout_etag    text,
    checkin_comment  text NOT NULL DEFAULT '',
    approval         text CHECK (approval IN ('pending', 'approved', 'rejected')),
    approved_at      timestamptz,
    approval_comment text NOT NULL DEFAULT '',
    hold             boolean NOT NULL DEFAULT false
);
CREATE INDEX site_doc_meta_library ON site_doc_meta (library_id);

-- Approvals: of a page (publishing), a file or an item (content approval),
-- or a sign-off anyone asks for. mode: any one approver decides, or all
-- must approve.
CREATE TABLE site_approvals (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    site_id      bigint NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
    target       text NOT NULL CHECK (target IN ('page', 'file', 'item')),
    -- What it is for: publishing, content approval or a sign-off.
    purpose      text NOT NULL CHECK (purpose IN ('publish', 'content', 'signoff')),
    target_id    bigint NOT NULL,
    -- The list or library the item or file is in (0 for a page).
    container_id bigint NOT NULL DEFAULT 0,
    title        text NOT NULL,
    message      text NOT NULL DEFAULT '',
    requested_by bigint REFERENCES users (id) ON DELETE SET NULL,
    approvers    bigint[] NOT NULL,
    mode         text NOT NULL CHECK (mode IN ('any', 'all')),
    status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    due_at       timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    decided_at   timestamptz
);
CREATE INDEX site_approvals_pending ON site_approvals USING gin (approvers) WHERE status = 'pending';
CREATE INDEX site_approvals_target ON site_approvals (target, target_id);

CREATE TABLE site_approval_responses (
    approval_id bigint NOT NULL REFERENCES site_approvals (id) ON DELETE CASCADE,
    user_id     bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    decision    text NOT NULL CHECK (decision IN ('approved', 'rejected')),
    comment     text NOT NULL DEFAULT '' CHECK (length(comment) <= 2000),
    at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (approval_id, user_id)
);

-- Alerts: tell someone of changes to a list or library, at once or once a
-- day (pending holds what the next summary says).
CREATE TABLE site_alerts (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    list_id    bigint REFERENCES site_lists (id) ON DELETE CASCADE,
    library_id bigint REFERENCES site_libraries (id) ON DELETE CASCADE,
    frequency  text NOT NULL CHECK (frequency IN ('now', 'daily')),
    pending    text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((list_id IS NULL) <> (library_id IS NULL))
);
CREATE UNIQUE INDEX site_alerts_list ON site_alerts (user_id, list_id) WHERE list_id IS NOT NULL;
CREATE UNIQUE INDEX site_alerts_library ON site_alerts (user_id, library_id) WHERE library_id IS NOT NULL;

-- +goose Down
DROP TABLE site_alerts, site_approval_responses, site_approvals, site_doc_meta, site_list_item_versions,
    site_list_items, site_views, site_columns, site_lists, site_libraries, site_page_versions, site_pages,
    site_grants, sites, site_scopes CASCADE;
