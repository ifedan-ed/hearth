-- ApptPollVotes on the poll fixture.
\set n random(1, 10000)
SELECT * FROM appt_poll_votes WHERE poll_id = :n::bigint ORDER BY id;
