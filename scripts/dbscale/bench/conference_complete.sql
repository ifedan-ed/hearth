-- ConferenceComplete after conference_occurrences.sql on a fresh scale database.
SELECT id AS m FROM talk_meetings WHERE token='q000000000000000000001' \gset
BEGIN;
UPDATE conference_occurrences SET state='running', generation=1, due_at=now()+interval '90 seconds' WHERE meeting_id=:m;
UPDATE conference_occurrences o
SET remote_id = (:m)::text, applied_revision = 1,
    guest_sealed = CASE WHEN NOT o.retired THEN decode(repeat(md5((:m)::text),12),'hex')::bytea END,
    state = CASE
        WHEN 'ready'::text = 'uncertain' AND (NOT o.retired OR (:m)::text = '') THEN 'uncertain'
        WHEN o.revision <> 1 THEN 'pending'
        ELSE 'ready'::text END,
    due_at = CASE
        WHEN 'ready'::text = 'uncertain' AND o.retired AND (:m)::text = '' THEN NULL
        WHEN -1::int >= 0 THEN now() + make_interval(secs => -1::int)
        WHEN o.revision <> 1 AND ('ready'::text <> 'uncertain' OR o.retired) THEN now() END,
    completed_at = CASE WHEN o.retired AND
        ((o.revision = 1 AND -1::int < 0) OR ('ready'::text = 'uncertain' AND (:m)::text = ''))
        THEN now() END
WHERE o.meeting_id = :m AND o.generation = 1 AND o.state = 'running'
  AND o.owner_id = 1 AND o.provider = 'zoom' AND o.connection_id = ('z' || lpad('1',42,'0'));
ROLLBACK;
