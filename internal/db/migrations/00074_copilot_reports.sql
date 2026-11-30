-- +goose Up
-- Reports and infographics the Copilot makes (docs/plans/copilot-decks.md,
-- steps P6 and P7) are kept as presentations are: with their chat, the
-- request read as the person, the state once made and the file, until
-- the person saves it. One table for all three (kind), so a report's
-- pictures and figures use copilot_presentation_art, every job the
-- "slides" lane and every card the same routes' rules; the file column
-- holds the .pptx, the .docx or the infographic's PNG.
ALTER TABLE copilot_presentations ADD COLUMN kind text NOT NULL DEFAULT 'presentation' CHECK (kind IN ('presentation', 'report', 'infographic'));
ALTER TABLE copilot_presentations RENAME COLUMN pptx TO file;

-- +goose Down
ALTER TABLE copilot_presentations RENAME COLUMN file TO pptx;
DELETE FROM copilot_presentations WHERE kind <> 'presentation';
ALTER TABLE copilot_presentations DROP COLUMN kind;
