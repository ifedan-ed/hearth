-- +goose Up
-- A task list's sections, in order (Tasks, as Todoist has them): the
-- names a list shows its tasks under, kept here so an empty section stays
-- and the order is the person's. Which section a task is in is on the task
-- itself (X-HEARTH-SECTION in its VTODO), so phones keep it.
ALTER TABLE pim_collections ADD COLUMN task_sections text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE pim_collections DROP COLUMN task_sections;
