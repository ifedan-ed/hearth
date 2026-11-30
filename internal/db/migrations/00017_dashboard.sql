-- +goose Up
-- The dashboard's widgets a person chose, in their order (Customize on
-- the dashboard). No row: they never chose, and every widget shows in
-- the order the modules give.
CREATE TABLE dashboard_layouts (
    user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    widgets    text[] NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE dashboard_layouts;
