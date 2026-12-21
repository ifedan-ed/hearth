-- After fill.sql on the test database only. Every one of the 200
-- organisers has all three providers. The binary fields approximate
-- token sizes with opaque synthetic bytes, with no usable credentials.
INSERT INTO conference_connections
    (id, user_id, provider, registration, host_id, org_id, email, status, access_sealed, refresh_sealed, expires_at)
SELECT left(p.provider, 1) || lpad(u.id::text, 42, '0'), u.id, p.provider, repeat('r', 43),
       'host-' || u.id, CASE WHEN p.provider='google_meet' THEN '' ELSE 'org-' || (u.id % 5) END,
       'organiser' || u.id || '@example.invalid', 'ready',
       (SELECT decode(string_agg(md5(p.provider || u.id || '-' || n), ''), 'hex') FROM generate_series(1,48) n),
       (SELECT decode(string_agg(md5(p.provider || u.id || '-' || n), ''), 'hex') FROM generate_series(49,80) n),
       now() + interval '30 minutes'
FROM users u CROSS JOIN (VALUES ('google_meet'), ('teams'), ('zoom')) p(provider);
INSERT INTO conference_connection_versions (user_id, provider)
SELECT user_id, provider FROM conference_connections;
ANALYZE conference_connection_versions;
ANALYZE conference_connections;
