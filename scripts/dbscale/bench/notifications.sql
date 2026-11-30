-- The header: unread notifications and the newest (every page).
\set u random(1, 200)
SELECT count(*) FROM notifications WHERE user_id = :u AND read_at IS NULL;
SELECT * FROM notifications WHERE user_id = :u ORDER BY id DESC LIMIT 20;
