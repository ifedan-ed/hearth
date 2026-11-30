-- pim.sql: calendars, address books and their entries on top of fill.sql,
-- for measuring the content index's two statements on a search's path
-- (internal/index/pimsrc: ReadableCollections for a person's areas,
-- ObjectBriefs for the check of a page of hits): two calendars and an
-- address book an account (600 collections), 60,000 entries (the first
-- account's address book holds 10,000 cards, the rest spread evenly:
-- events with a private one in fifty, tasks, cards), and 500 shares (to
-- people, groups and teams).
--
--   docker exec -i CONTAINER psql -U hearth -d hearth -X -q < pim.sql
\set ON_ERROR_STOP on
SELECT setseed(0.33);
BEGIN;
INSERT INTO pim_collections (owner_id, kind, uri, name, components)
SELECT u.id, k.kind, k.uri, k.name, k.comps
FROM users u CROSS JOIN (VALUES ('calendar', 'personal', 'Personal', ARRAY['VEVENT', 'VTODO']),
                                ('calendar', 'work', 'Work', ARRAY['VEVENT', 'VTODO']),
                                ('addressbook', 'contacts', 'Contacts', ARRAY[]::text[])) AS k (kind, uri, name, comps)
ON CONFLICT DO NOTHING;

-- Entries: n spread over the collections; the heavy account's cards on top.
INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, first_start, title)
SELECT c.id, 'o' || g || '.x', 'uid-' || c.id || '-' || g, md5(c.id::text || g), x.comp,
       'BEGIN:' || x.comp || E'\nSUMMARY:entry ' || g || CASE WHEN x.comp = 'VEVENT' AND g % 50 = 0 THEN E'\nCLASS:PRIVATE' ELSE '' END || E'\nEND:' || x.comp,
       80, CASE WHEN x.comp = 'VEVENT' THEN now() - (g || ' hours')::interval END, 'entry ' || g
FROM pim_collections c
CROSS JOIN generate_series(1, 83) g
CROSS JOIN LATERAL (SELECT CASE WHEN c.kind = 'addressbook' THEN 'VCARD' WHEN g % 4 = 0 THEN 'VTODO' ELSE 'VEVENT' END AS comp) x
WHERE c.kind <> 'subscription';
INSERT INTO pim_objects (collection_id, uri, uid, etag, component, data, size, title)
SELECT c.id, 'big' || g || '.vcf', 'big-' || g, md5('big' || g), 'VCARD', E'BEGIN:VCARD\nFN:card ' || g || E'\nEND:VCARD', 40, 'card ' || g
FROM (SELECT id FROM pim_collections WHERE kind = 'addressbook' ORDER BY owner_id LIMIT 1) c
CROSS JOIN generate_series(1, 10000) g;

-- Shares: 300 to people, 100 to groups, 100 to teams.
INSERT INTO pim_shares (collection_id, share_type, with_user_id, writable)
SELECT c.id, 'user', u.id, random() < 0.3
FROM (SELECT id, owner_id, row_number() OVER (ORDER BY id) AS n FROM pim_collections) c
JOIN (SELECT id, row_number() OVER (ORDER BY id) AS n FROM users) u ON u.n = 1 + (c.n * 7) % (SELECT count(*) FROM users)
WHERE c.n <= 300 AND u.id <> c.owner_id
ON CONFLICT DO NOTHING;
INSERT INTO pim_shares (collection_id, share_type, with_group_id)
SELECT c.id, 'group', g.id
FROM (SELECT id, row_number() OVER (ORDER BY id DESC) AS n FROM pim_collections) c
JOIN (SELECT id, row_number() OVER (ORDER BY id) AS n FROM groups) g ON g.n = 1 + c.n % (SELECT count(*) FROM groups)
WHERE c.n <= 100
ON CONFLICT DO NOTHING;
INSERT INTO pim_shares (collection_id, share_type, with_team_id)
SELECT c.id, 'team', t.id
FROM (SELECT id, row_number() OVER (ORDER BY id DESC) AS n FROM pim_collections) c
JOIN (SELECT id, row_number() OVER (ORDER BY id) AS n FROM teams) t ON t.n = 1 + c.n % (SELECT count(*) FROM teams)
WHERE c.n > 100 AND c.n <= 200
ON CONFLICT DO NOTHING;
COMMIT;
ANALYZE pim_collections, pim_objects, pim_shares;
