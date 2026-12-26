-- +goose Up
-- The mail's own backup (internal/backup mail.go): whether it is made, and
-- whether at the time of Hearth's backup or at one of its own. Its runs are
-- rows of backup_runs with a kind of their own.
ALTER TABLE backup_settings
    ADD COLUMN mail_on     boolean  NOT NULL DEFAULT true,
    ADD COLUMN mail_apart  boolean  NOT NULL DEFAULT false,
    ADD COLUMN mail_hour   smallint NOT NULL DEFAULT 2 CHECK (mail_hour BETWEEN 0 AND 23),
    ADD COLUMN mail_minute smallint NOT NULL DEFAULT 0 CHECK (mail_minute BETWEEN 0 AND 59);
ALTER TABLE backup_runs DROP CONSTRAINT backup_runs_kind_check;
-- previous-release-safe: one kind more than before; previous writers write only the three they know
ALTER TABLE backup_runs ADD CONSTRAINT backup_runs_kind_check CHECK (kind IN ('backup', 'test', 'restore', 'mail'));

-- +goose Down
DELETE FROM backup_runs WHERE kind = 'mail';
ALTER TABLE backup_runs DROP CONSTRAINT backup_runs_kind_check;
ALTER TABLE backup_runs ADD CONSTRAINT backup_runs_kind_check CHECK (kind IN ('backup', 'test', 'restore'));
ALTER TABLE backup_settings DROP COLUMN mail_minute, DROP COLUMN mail_hour, DROP COLUMN mail_apart, DROP COLUMN mail_on;
