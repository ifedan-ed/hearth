-- The content index: what a page of hits shows of calendar and contact
-- entries (ObjectBriefs: thirty by id, without their text).
\set a random(1, 50000)
SELECT id, collection_id, uri, component, title, first_start, modified_at,
    (component IN ('VEVENT', 'VTODO') AND data ~* '\nCLASS:(PRIVATE|CONFIDENTIAL)')::boolean AS private
FROM pim_objects WHERE id = ANY(ARRAY(SELECT (SELECT min(id) FROM pim_objects) + :a + g * 37 FROM generate_series(0, 29) g)::bigint[]);
