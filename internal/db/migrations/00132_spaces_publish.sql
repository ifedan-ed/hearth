-- +goose Up
-- Spaces in place of Nextcloud Collectives (docs/plans/spaces-collectives.md).
--
-- Publishing to the web: a public link may show a whole space ('space',
-- target the space), its wiki ('wiki', target the space) or one page and
-- the wiki pages under it ('page', target the page; the kind was there
-- for this). internal/spaces publish.go says what each shows.
ALTER TABLE public_links DROP CONSTRAINT public_links_kind_check,
    ADD CONSTRAINT public_links_kind_check CHECK (kind IN ('form', 'table_view', 'page', 'space', 'wiki'));

-- The wiki's tree in an order of the writers' choosing (sort_order among
-- siblings, then the title), an emoji per page, pages that are templates,
-- and the trash: a deleted page keeps its row with deleted_at set (with
-- every page under it, at the same instant), and is gone for good after
-- the trash's days (spaces' "space-page-trash" job) or when emptied.
ALTER TABLE space_pages
    ADD COLUMN sort_order  int NOT NULL DEFAULT 0,
    ADD COLUMN icon        text NOT NULL DEFAULT '' CHECK (length(icon) <= 16),
    ADD COLUMN is_template boolean NOT NULL DEFAULT false,
    ADD COLUMN deleted_at  timestamptz,
    ADD COLUMN deleted_by  bigint REFERENCES users (id) ON DELETE SET NULL;

-- Today's order is the title's; keep it as the first stored order.
UPDATE space_pages p SET sort_order = o.n
FROM (SELECT id, row_number() OVER (PARTITION BY space_id, parent_id ORDER BY lower(title), id)::int AS n
      FROM space_pages WHERE kind = 'wiki') o
WHERE p.id = o.id;

CREATE INDEX space_pages_trash ON space_pages (space_id, deleted_at) WHERE deleted_at IS NOT NULL;

-- The sharing policy's switch for publishing spaces to the web (O5's
-- kind: any on wins). Off leaves file links alone; no_links stops both.
ALTER TABLE security_policies ADD COLUMN no_publish boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE security_policies DROP COLUMN no_publish;
DROP INDEX space_pages_trash;
DELETE FROM space_pages WHERE deleted_at IS NOT NULL;
ALTER TABLE space_pages DROP COLUMN sort_order, DROP COLUMN icon, DROP COLUMN is_template, DROP COLUMN deleted_at, DROP COLUMN deleted_by;
DELETE FROM public_links WHERE kind IN ('space', 'wiki');
ALTER TABLE public_links DROP CONSTRAINT public_links_kind_check,
    ADD CONSTRAINT public_links_kind_check CHECK (kind IN ('form', 'table_view', 'page'));
