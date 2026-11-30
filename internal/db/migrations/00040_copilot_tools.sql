-- +goose Up
-- The Copilot's tool registry (internal/copilot/tool, docs/copilot-v2.md
-- step S1).
--
-- ai_settings.tool_limits: a deployment's limits, set by its admins
-- (Administration, Copilot): calls per person per day, by tool name, as
-- {"search_files": 200}. A tool not named has no limit, and the column
-- starts empty: Hearth sets no limit of its own. It sits in the settings
-- row every turn already reads, so a turn without limits asks nothing
-- more before its first word.
ALTER TABLE ai_settings ADD COLUMN tool_limits jsonb NOT NULL DEFAULT '{}';

-- What each person used of a limited tool today: one row per person and
-- tool, its count reset when the day (in the person's time zone)
-- changes, so the table never grows with time. Only tools with a limit
-- are counted.
CREATE TABLE copilot_tool_usage (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    tool    text NOT NULL,
    day     date NOT NULL,
    calls   integer NOT NULL,
    PRIMARY KEY (user_id, tool)
);

-- A tool result's data for its own view in the chat (a figure, a list of
-- papers), as the tool gave it; NULL for a tool drawn as a step line.
ALTER TABLE copilot_messages ADD COLUMN view jsonb;

-- +goose Down
ALTER TABLE copilot_messages DROP COLUMN view;
DROP TABLE copilot_tool_usage;
ALTER TABLE ai_settings DROP COLUMN tool_limits;
