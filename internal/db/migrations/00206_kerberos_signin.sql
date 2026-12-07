-- +goose Up
-- Kerberos sign-in (internal/kerbsignin; docs/decisions.md, "Kerberos
-- sign-in"): browsers on computers joined to an Active Directory,
-- FreeIPA or MIT realm sign in with HTTP Negotiate, checked with the
-- realm's keytab. A new table only: the previous release never reads it.

-- Administration, Sign-in, Kerberos. No row until an admin saves; off
-- until then and until switched on.
CREATE TABLE kerberos_settings (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    enabled    boolean NOT NULL,
    -- The realm whose users sign in (upper case, as realms are written).
    realm      text NOT NULL CHECK (length(realm) <= 255),
    -- Hearth's service principal, HTTP/<host>@<REALM>.
    spn        text NOT NULL CHECK (length(spn) <= 512),
    -- The keytab file, sealed with the master key (secretbox, context
    -- "kerberos:keytab"); NULL until uploaded.
    keytab_enc bytea,
    -- How a principal finds its account: username (the principal's name
    -- is the username) or email (it is the local part of the address).
    mapping    text NOT NULL CHECK (mapping IN ('username', 'email')),
    -- A principal with no account: refused (refuse), or given one when
    -- creating accounts is open (create; with the username mapping only).
    unknown    text NOT NULL CHECK (unknown IN ('refuse', 'create')),
    -- Kerberos counts as both factors (smart cards, Windows Hello for
    -- Business): no second step is asked and two-factor policies are met.
    strong     boolean NOT NULL,
    -- The sign-in page tries Kerberos by itself when it opens.
    silent     boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT (unknown = 'create' AND mapping <> 'username'))
);

-- +goose Down
DROP TABLE kerberos_settings;
