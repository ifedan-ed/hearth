-- +goose Up
-- Why a lane's backlog is held back now ("server busy: memory 86 %",
-- "rate: 60 a minute"), as the process running the lane last saw it.
-- Admin, Jobs reads it from here, not from its own process's memory,
-- because the web process that answers Admin runs no lane when web and
-- jobs run apart (HEARTH_ROLE; docs/decisions.md, "Web and jobs apart").
-- Written only when the reason changes, and again every half minute
-- while held, so a reason older than two minutes is one no process holds
-- any more (its process stopped) and is not shown.
CREATE TABLE job_lane_held (
    lane       text PRIMARY KEY,
    held       text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE job_lane_held;
