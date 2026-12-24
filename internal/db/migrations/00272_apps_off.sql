-- +goose Up
-- The apps an admin switched off in Administration, Apps
-- (internal/appswitch): a row an app, none for an app that is on, so an
-- app added later is on. The Copilot's and Office's switches are not
-- here: they are their own settings' (ai_settings, office_settings). An
-- app that is off only because it needs another has no row either.
-- A new table: the previous release neither reads nor writes it.
CREATE TABLE apps_off (
    app text PRIMARY KEY,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE apps_off;
