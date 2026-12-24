-- Administration, Apps (internal/appswitch): the apps switched off, read
-- whole and kept for a few seconds by each process.

-- name: AppsOff :many
SELECT app FROM apps_off ORDER BY app;

-- name: AppSetOff :execrows
INSERT INTO apps_off (app) VALUES (@app) ON CONFLICT (app) DO NOTHING;

-- name: AppSetOn :execrows
DELETE FROM apps_off WHERE app = @app;
