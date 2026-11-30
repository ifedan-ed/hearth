-- +goose Up
-- Theming, as Nextcloud's theming app: the instance's name, slogan,
-- primary colour, background, links and images (admins), and each
-- person's own theme, colour and background. Every setting has one
-- explicit value; the defaults are written here, so the admin screen shows
-- them as they are rather than hiding them behind empty fields.
CREATE TABLE theming (
    id               boolean PRIMARY KEY DEFAULT true CHECK (id),
    name             text NOT NULL DEFAULT 'Hearth',
    slogan           text NOT NULL DEFAULT '',
    primary_color    text NOT NULL DEFAULT '#0082c9',
    -- 'default' (Hearth's soft gradient in the primary colour), 'color'
    -- (background_color) or 'image' (the background image).
    background_kind  text NOT NULL DEFAULT 'default' CHECK (background_kind IN ('default', 'color', 'image')),
    background_color text NOT NULL DEFAULT '#0082c9',
    imprint_url      text NOT NULL DEFAULT '',
    privacy_url      text NOT NULL DEFAULT '',
    -- Whether people may choose their own colour and background.
    user_theming     boolean NOT NULL DEFAULT true,
    updated_at       timestamptz NOT NULL DEFAULT now()
);
INSERT INTO theming DEFAULT VALUES;

-- The instance's images: logo (sign-in page), header logo, favicon and
-- background. A kind with no row has no image (the name is shown instead
-- of a logo; the browser's default icon; the background colour).
CREATE TABLE theming_images (
    kind       text PRIMARY KEY CHECK (kind IN ('logo', 'logoheader', 'favicon', 'background')),
    mime       text NOT NULL,
    data       bytea NOT NULL,
    etag       text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- A person's own theming. 'instance' in a colour or background column
-- means the instance's own value; anything else is theirs.
CREATE TABLE user_theming (
    user_id          bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    -- system, light, dark, light-contrast or dark-contrast.
    theme            text NOT NULL DEFAULT 'system' CHECK (theme IN ('system', 'light', 'dark', 'light-contrast', 'dark-contrast')),
    dyslexia_font    boolean NOT NULL DEFAULT false,
    primary_color    text NOT NULL DEFAULT 'instance',
    -- 'instance', a colour, or 'image' (their own uploaded picture).
    background       text NOT NULL DEFAULT 'instance',
    background_mime  text NOT NULL DEFAULT '',
    background_data  bytea,
    background_etag  text NOT NULL DEFAULT '',
    updated_at       timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE user_theming;
DROP TABLE theming_images;
DROP TABLE theming;
