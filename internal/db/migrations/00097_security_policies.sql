-- +goose Up
-- Security policies (docs/plans/organisations.md, O2): two-factor
-- required for everyone or for chosen groups, with a grace period. Off
-- unless an admin saves a policy; a Hearth with none behaves as before.

-- The ways that count for a two-factor policy, one setting for the
-- instance: an authenticator app, a passkey, an emailed code. No row
-- until an admin chooses: the first two (orgpolicy.DefaultMethods).
CREATE TABLE security_settings (
    id      boolean PRIMARY KEY DEFAULT true CHECK (id),
    methods text[] NOT NULL CHECK (methods <@ '{totp,passkey,email_code}' AND cardinality(methods) > 0)
);

-- A policy for everyone (group_id null, one at most) or for one group.
-- A person's policy is the strictest of the ones covering them
-- (internal/orgpolicy).
CREATE TABLE security_policies (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    group_id      bigint UNIQUE REFERENCES groups (id) ON DELETE CASCADE,
    two_factor    boolean NOT NULL DEFAULT false,
    -- The grace period: sign-ins, and days from the first sign-in under
    -- the policy; whichever ends first. 0 and 0: at the next sign-in.
    grace_signins integer NOT NULL DEFAULT 3 CHECK (grace_signins BETWEEN 0 AND 100),
    grace_days    integer NOT NULL DEFAULT 14 CHECK (grace_days BETWEEN 0 AND 365),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX security_policies_everyone ON security_policies ((true)) WHERE group_id IS NULL;

-- Each person's grace period under a two-factor policy: when it began
-- and how many sign-ins it has had. Removed once a way is set up; spent
-- at once by an admin's two-factor reset and for invited accounts.
CREATE TABLE two_factor_grace (
    user_id  bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    first_at timestamptz NOT NULL DEFAULT now(),
    signins  integer NOT NULL DEFAULT 0
);

-- The person chose emailed codes as their second step (proved by a code
-- sent to the address then); cleared when the address changes.
ALTER TABLE users ADD COLUMN email_code_at timestamptz;

-- +goose Down
ALTER TABLE users DROP COLUMN email_code_at;
DROP TABLE two_factor_grace, security_policies, security_settings;
