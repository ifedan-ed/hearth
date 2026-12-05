-- +goose Up
-- Mail in phone profiles is on by default (the owner, 2026-12-05): the
-- profile carries the person's Hearth Mail mailboxes unless an admin
-- switches that off (Administration, Mailboxes).
ALTER TABLE mail_provisioning ALTER COLUMN mail_in_profile SET DEFAULT true;

-- Existing installs: a stored false was either the old default, never
-- touched, or an admin's choice. Every save of Administration, Mailboxes
-- wrote the switch (false when untouched), so the stored value alone
-- cannot tell them apart; the audit log can: an admin who switched it
-- off had switched it on first, which left a save with mailInProfile
-- true. Such an install keeps its false; every other one is turned on.
UPDATE mail_provisioning SET mail_in_profile = true
WHERE NOT mail_in_profile
  AND NOT EXISTS (SELECT 1 FROM audit_log
                  WHERE action = 'admin.mail_provisioning_changed'
                    AND details -> 'mailInProfile' = 'true'::jsonb);

-- +goose Down
-- Only the default goes back: the values stay as admins left them.
ALTER TABLE mail_provisioning ALTER COLUMN mail_in_profile SET DEFAULT false;
