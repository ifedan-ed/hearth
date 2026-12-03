-- +goose Up
-- A person's Tasks settings: their Inbox (the task list made for them,
-- Todoist's way, the first time Tasks needs one) and the list new tasks go
-- to when none is named (empty: the Inbox). inbox_made records that the
-- Inbox was made once, so a listing does not make it again after it was
-- deleted; it comes back only when a task needs somewhere to go.
CREATE TABLE task_prefs (
    user_id      bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    inbox_id     bigint REFERENCES pim_collections (id) ON DELETE SET NULL,
    inbox_made   boolean NOT NULL DEFAULT false,
    default_list bigint REFERENCES pim_collections (id) ON DELETE SET NULL
);
CREATE INDEX task_prefs_inbox ON task_prefs (inbox_id);
CREATE INDEX task_prefs_default ON task_prefs (default_list);

-- +goose Down
DROP TABLE task_prefs;
