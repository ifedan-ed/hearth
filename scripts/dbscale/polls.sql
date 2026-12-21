-- On a test machine only, after fill.sql. 10,000 polls, 80,000
-- options and 200,000 answers. The first owner is number one.
BEGIN;
WITH people AS (
    SELECT id, row_number() OVER (ORDER BY id) AS n FROM users
)
INSERT INTO appt_polls (owner_id, token, title, zone)
SELECT u.id, 'poll-' || n || '-' || g, 'Review ' || g, 'UTC'
FROM people u CROSS JOIN generate_series(1, 50) g;

INSERT INTO appt_poll_options (poll_id, starts_at, ends_at)
SELECT id, now() + g * interval '1 day', now() + g * interval '1 day' + interval '30 minutes'
FROM appt_polls CROSS JOIN generate_series(1, 8) g;

INSERT INTO appt_poll_votes (poll_id, name, answers, token_hash)
SELECT p.id, 'Guest ' || g, jsonb_build_object(p.first_choice::text, 'yes'), sha256((p.id || ':' || g)::bytea)
FROM (SELECT poll_id AS id, min(id) AS first_choice FROM appt_poll_options GROUP BY poll_id) p
CROSS JOIN generate_series(1, 20) g;
COMMIT;
