-- +goose Up
-- Session limits in the security policies (docs/plans/organisations.md,
-- O3): sign out after so many minutes unused, and a longest session in
-- hours after sign-in. 0 is off (SESSION_IDLE_HOURS and SESSION_MAX_DAYS
-- stand alone). The native apps lock instead of signing out.
ALTER TABLE security_policies
    ADD COLUMN idle_minutes integer NOT NULL DEFAULT 0 CHECK (idle_minutes = 0 OR idle_minutes BETWEEN 5 AND 1440),
    ADD COLUMN max_hours    integer NOT NULL DEFAULT 0 CHECK (max_hours BETWEEN 0 AND 8760);

-- +goose Down
ALTER TABLE security_policies DROP COLUMN idle_minutes, DROP COLUMN max_hours;
