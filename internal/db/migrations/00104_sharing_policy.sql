-- +goose Up
-- The sharing policy in the security policies (docs/plans/
-- organisations.md, O5), each a switch or one number, strictest wins:
-- no public links (file links, links by mail, and Tables', Forms' and
-- Spaces' links; existing ones of the people covered stop working),
-- links only with a password, links ending within link_days days (0 is
-- no limit), no sharing with other servers (federation, both ways), no
-- guests (sharing with addresses outside).
ALTER TABLE security_policies
    ADD COLUMN no_links      boolean NOT NULL DEFAULT false,
    ADD COLUMN link_password boolean NOT NULL DEFAULT false,
    ADD COLUMN link_days     integer NOT NULL DEFAULT 0 CHECK (link_days BETWEEN 0 AND 365),
    ADD COLUMN no_federation boolean NOT NULL DEFAULT false,
    ADD COLUMN no_guests     boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE security_policies DROP COLUMN no_links, DROP COLUMN link_password, DROP COLUMN link_days,
    DROP COLUMN no_federation, DROP COLUMN no_guests;
