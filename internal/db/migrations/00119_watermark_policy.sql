-- +goose Up
-- Watermarks in the sharing policy (docs/plans/organisations.md, O5),
-- each a switch, any on wins: watermark_links marks the PDFs and
-- pictures opened, previewed or downloaded through the covered people's
-- public links; watermark_views marks those the covered people open
-- without the right to change them (shared with them, in a space they
-- only read); watermark_office opens such Office documents in Hearth
-- Office's secure view with the same mark. Never end-to-end items: the
-- server cannot read them.
ALTER TABLE security_policies
    ADD COLUMN watermark_links  boolean NOT NULL DEFAULT false,
    ADD COLUMN watermark_views  boolean NOT NULL DEFAULT false,
    ADD COLUMN watermark_office boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE security_policies DROP COLUMN watermark_links, DROP COLUMN watermark_views, DROP COLUMN watermark_office;
