# Passwords' server: Vaultwarden 1.37.5 (AGPL-3.0, unchanged), pinned by
# digest. A new version is a new line here, after scripts/test-passwords.sh
# (Bitwarden's own CLI against Hearth's protocol code) passes on it.
FROM vaultwarden/server:1.37.5@sha256:4fe17f415f90087377d37c755e0ea3cf189dcc6794e49cdd2a9adbb4937d9e1f

# What vault.example serves besides the API (docs/decisions.md,
# "Passwords: security keys"): not Bitwarden's web vault, which stays
# off, but only
#   - Bitwarden's three WebAuthn connector pages and what they load, from
#     the web vault this image ships (GPL-3.0, unchanged): Bitwarden's
#     apps open them on the vault's own address to sign in with a
#     security key, so the key's relying party is the vault's address;
#   - Hearth's own page for adding a security key (pages/hearth-key.*),
#     which must run on the same address for the same reason;
#   - index.html, sending a browser that opens the address to Hearth's
#     Passwords (Vaultwarden needs an index.html to serve any page).
# The rest of the web vault is removed, so turning its folder on cannot
# bring the web vault back.
#
# HEARTH_URL is Hearth's own address, the only place Hearth's key page
# hands its result to (one explicit value, from the deploy; no default).
ARG HEARTH_URL
COPY pages/ /vault-pages/
RUN set -eu; \
    case "$HEARTH_URL" in https://*|http://localhost:*) ;; *) echo "HEARTH_URL must be Hearth's https address" >&2; exit 1;; esac; \
    case "$HEARTH_URL" in */) echo "HEARTH_URL without a trailing slash" >&2; exit 1;; esac; \
    cd /web-vault; \
    cp webauthn-connector.html webauthn-mobile-connector.html webauthn-fallback-connector.html /vault-pages/; \
    mkdir /vault-pages/connectors; \
    cp connectors/webauthn.*.js connectors/webauthn-fallback.*.js /vault-pages/connectors/; \
    cp styles.*.css styles.*.js /vault-pages/; \
    cp -r fonts images locales /vault-pages/; \
    rm -f /vault-pages/*.map /vault-pages/connectors/*.map; \
    sed -i "s|__HEARTH_URL__|$HEARTH_URL|g" /vault-pages/hearth-key.js /vault-pages/index.html; \
    ! grep -rq __HEARTH_URL__ /vault-pages/hearth-key.js /vault-pages/index.html; \
    cd /; rm -rf /web-vault
