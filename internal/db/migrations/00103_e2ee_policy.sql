-- +goose Up
-- The encryption policy in the security policies (docs/plans/
-- organisations.md, O4): '' none; 'default' a folder a person makes at
-- the top of their files starts end to end, and they may make it plain;
-- 'required' such a folder must be end to end (the server refuses a plain
-- one through every door: the web, WebDAV, the sync API). Strictest wins.
-- Never encryption at rest for the whole server (Maintainer): what is there
-- stays as its owner chose.
ALTER TABLE security_policies
    ADD COLUMN e2ee text NOT NULL DEFAULT '' CHECK (e2ee IN ('', 'default', 'required'));

-- +goose Down
ALTER TABLE security_policies DROP COLUMN e2ee;
