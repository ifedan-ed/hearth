-- PlugnmeetStillOpening just before a token is requested.
\set n random(1, 4000)
SELECT EXISTS (
    SELECT 1 FROM plugnmeet_cleanup c
    WHERE c.room_id = md5('m' || lpad(:n::text, 21, '0'))
      AND c.connection_id = repeat('a',64) AND c.generation = 0
      AND NOT c.retired AND NOT c.closing AND c.due_at > now()
);
