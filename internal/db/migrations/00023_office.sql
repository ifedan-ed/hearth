-- +goose Up
-- Office (internal/office): the admins' settings, one row, every value
-- explicit. The engine is named here and nowhere else; there is no
-- fallback from one engine to the other. Addresses are empty until an
-- admin (or `hearth office set`) fills them, and Office says it is not set
-- up until they are.
CREATE TABLE office_settings (
    id                          boolean PRIMARY KEY DEFAULT true CHECK (id),
    -- hearth-office (the Euro-Office fork, the default), collabora, or
    -- none (Office switched off).
    engine                      text NOT NULL DEFAULT 'hearth-office'
                                CHECK (engine IN ('hearth-office', 'collabora', 'none')),
    -- Each engine's two addresses: where browsers load it (url) and where
    -- Hearth's server reads its discovery (internal_url).
    hearth_office_url           text NOT NULL DEFAULT '',
    hearth_office_internal_url  text NOT NULL DEFAULT '',
    collabora_url               text NOT NULL DEFAULT '',
    collabora_internal_url      text NOT NULL DEFAULT '',
    -- Hearth's own address as the engine's server reaches it (WOPISrc).
    wopi_url                    text NOT NULL DEFAULT '',
    -- The WOPI allow list: networks (CIDR) the engine's requests may come
    -- from. Empty: any address (the token and the proof key still apply).
    wopi_allow                  text[] NOT NULL DEFAULT '{}',
    -- Who may use Office: these groups' members only. Empty: everyone.
    group_ids                   bigint[] NOT NULL DEFAULT '{}',
    -- Which extensions open in Office (lower case, no dot), narrowed
    -- further by what the engine's discovery offers. Plain text and CSV
    -- stay with Files' own viewer, as in Nextcloud.
    extensions                  text[] NOT NULL DEFAULT
        '{docx,xlsx,pptx,odt,ods,odp,doc,xls,ppt,rtf,docm,xlsm,pptm,dotx,xltx,potx,ott,ots,otp}',
    -- The format of new documents: ooxml (docx, xlsx, pptx) or odf.
    default_format              text NOT NULL DEFAULT 'ooxml' CHECK (default_format IN ('ooxml', 'odf')),
    -- Secure view: a watermark (and no download, print or copy out) when
    -- any of the conditions below holds.
    watermark_enabled           boolean NOT NULL DEFAULT false,
    -- {user}, {email} and {date} are filled in per person.
    watermark_text              text NOT NULL DEFAULT '{user} {date}',
    watermark_all               boolean NOT NULL DEFAULT false,
    watermark_read_only         boolean NOT NULL DEFAULT false,
    watermark_shares            boolean NOT NULL DEFAULT false,
    watermark_links             boolean NOT NULL DEFAULT false,
    watermark_hide_download     boolean NOT NULL DEFAULT false,
    watermark_group_ids         bigint[] NOT NULL DEFAULT '{}',
    watermark_tag_ids           bigint[] NOT NULL DEFAULT '{}',
    -- The editor's assistant (Hearth Assistant in Hearth Office): off by
    -- default; the model is one explicit LiteLLM model name.
    ai_enabled                  boolean NOT NULL DEFAULT false,
    ai_model                    text NOT NULL DEFAULT '',
    updated_at                  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO office_settings DEFAULT VALUES;

-- A person's own Office settings. No row: the defaults below.
CREATE TABLE user_office (
    user_id         bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    -- tabbed (the ribbon) or compact (one toolbar row).
    interface       text NOT NULL DEFAULT 'tabbed' CHECK (interface IN ('tabbed', 'compact')),
    -- hearth (follow Hearth's own light or dark), light or dark.
    theme           text NOT NULL DEFAULT 'hearth' CHECK (theme IN ('hearth', 'light', 'dark')),
    -- Sealed with the master key (internal/secretbox), bound to the user.
    zotero_key      bytea,
    -- The document-signing certificate (PEM) with its CA chain, and its
    -- private key sealed.
    sign_cert       text NOT NULL DEFAULT '',
    sign_ca         text NOT NULL DEFAULT '',
    sign_key        bytea,
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- Shared templates offered on "New": the file lives in the primary store
-- at office/templates/<id>.
CREATE TABLE office_templates (
    id          bigserial PRIMARY KEY,
    -- document, spreadsheet or presentation.
    kind        text NOT NULL CHECK (kind IN ('document', 'spreadsheet', 'presentation')),
    name        text NOT NULL,
    -- The extension new files get (docx, ott -> odt is done by the code).
    ext         text NOT NULL,
    size        bigint NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- Extra fonts served to the editor: files in the primary store at
-- office/fonts/<id>, copied to the engine's font folder.
CREATE TABLE office_fonts (
    id          bigserial PRIMARY KEY,
    name        text NOT NULL UNIQUE,
    size        bigint NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE office_fonts;
DROP TABLE office_templates;
DROP TABLE user_office;
DROP TABLE office_settings;
