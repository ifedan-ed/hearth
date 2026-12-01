-- +goose Up
-- Why a Copilot run answered before it had finished looking
-- (docs/plans/copilot-always-answers.md): '' it finished; steps, time or
-- context: it reached the turn's step limit, its time or the context
-- budget, and answered from what it had found. Such a run, like a
-- stopped or failed one, can be continued from its stored messages.
ALTER TABLE copilot_runs ADD COLUMN unfinished text NOT NULL DEFAULT ''
    CHECK (unfinished IN ('', 'steps', 'time', 'context'));

-- +goose Down
ALTER TABLE copilot_runs DROP COLUMN unfinished;
