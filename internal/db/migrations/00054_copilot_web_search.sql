-- +goose Up
-- The Copilot's web search (docs/copilot-v2.md, S4a): the name of a
-- search tool defined in LiteLLM (its /v1/search/<name>), chosen in
-- Administration, Copilot. Empty, as it starts, means web search is off;
-- there is no default tool and no second one.
ALTER TABLE ai_settings ADD COLUMN web_search text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ai_settings DROP COLUMN web_search;
