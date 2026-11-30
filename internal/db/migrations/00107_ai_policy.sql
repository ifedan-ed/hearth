-- +goose Up
-- The AI policy in the security policies (docs/plans/organisations.md,
-- O8), strictest wins: the Copilot off; only these chat models (a subset
-- of the admins' list; empty: any of it); web search off; the areas it
-- may not reach (mail, files, calendar, notes). Enforced in the turn's
-- one settings statement (internal/copilot), and the Office assistant's.
ALTER TABLE security_policies
    ADD COLUMN copilot_off   boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_models     text[] NOT NULL DEFAULT '{}' CHECK (cardinality(ai_models) <= 50),
    ADD COLUMN no_web_search boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_off_areas  text[] NOT NULL DEFAULT '{}' CHECK (ai_off_areas <@ '{mail,files,calendar,notes}');

-- +goose Down
ALTER TABLE security_policies DROP COLUMN copilot_off, DROP COLUMN ai_models, DROP COLUMN no_web_search, DROP COLUMN ai_off_areas;
