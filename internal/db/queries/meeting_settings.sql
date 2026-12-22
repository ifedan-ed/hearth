-- Administration, Meetings' saved settings (internal/meetingsettings):
-- one row a service, read whole at start and by the admin page.

-- name: MeetingSettingsAll :many
SELECT service, plain, secrets_sealed, updated_at FROM meeting_settings ORDER BY service;

-- name: MeetingSettingsSave :exec
INSERT INTO meeting_settings (service, plain, secrets_sealed, updated_at)
VALUES (@service, @plain, @secrets_sealed, now())
ON CONFLICT (service) DO UPDATE
    SET plain = EXCLUDED.plain, secrets_sealed = EXCLUDED.secrets_sealed, updated_at = now();

-- name: MeetingSettingsDelete :execrows
DELETE FROM meeting_settings WHERE service = @service;
