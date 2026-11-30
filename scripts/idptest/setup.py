#!/usr/bin/env python3
"""Configure a throwaway OIDC provider for Hearth's sign-in tests.

  setup.py keycloak <base> <admin:password> <redirect URIs> <post-logout URI>
  setup.py zitadel  <base> <personal access token> <redirect URIs> <post-logout URI>

Run with python3 -I by scripts/idp-server.sh, standard library only. It
makes Hearth's client, the groups claim and three people (alice, bob,
carol; see idp-server.sh) and prints the export lines the tests read. The
passwords are made up here and live as long as the container.
"""
import base64
import json
import secrets
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

PEOPLE = [
    # name, verified address, groups (Keycloak) or roles (Zitadel)
    ("alice", True, ["staff", "ward-4"]),
    ("bob", True, []),
    ("carol", False, []),
]
GROUPS = ["staff", "ward-4"]


def password():
    # Both providers' default complexity: upper, lower, digit, symbol.
    return "Aa1!" + secrets.token_urlsafe(15)


def call(method, url, token, body=None, form=None):
    data, headers = None, {"Authorization": "Bearer " + token} if token else {}
    if body is not None:
        data, headers["Content-Type"] = json.dumps(body).encode(), "application/json"
    if form is not None:
        data, headers["Content-Type"] = urllib.parse.urlencode(form).encode(), "application/x-www-form-urlencoded"
    req = urllib.request.Request(url, data=data, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            raw = r.read()
            loc = r.headers.get("Location", "")
    except urllib.error.HTTPError as e:
        raise SystemExit(f"{method} {url}: HTTP {e.code}: {e.read()[:500]!r}")
    if raw:
        return json.loads(raw)
    return {"location": loc}


def keycloak(base, admin, redirects, postlogout):
    user, pw = admin.split(":", 1)
    tok = call("POST", base + "/realms/master/protocol/openid-connect/token", None,
               form={"grant_type": "password", "client_id": "admin-cli", "username": user, "password": pw})["access_token"]
    a = base + "/admin/realms"
    # sslRequired none: the tests reach it over plain http on loopback.
    call("POST", a, tok, {"realm": "hearth", "enabled": True, "sslRequired": "none",
                          "accessTokenLifespan": 300, "offlineSessionIdleTimeout": 2592000})
    r = a + "/hearth"
    for g in GROUPS:
        call("POST", r + "/groups", tok, {"name": g})
    client_secret = secrets.token_urlsafe(24)
    call("POST", r + "/clients", tok, {
        "clientId": "hearth", "name": "Hearth", "enabled": True, "protocol": "openid-connect",
        "publicClient": False, "secret": client_secret, "clientAuthenticatorType": "client-secret",
        "standardFlowEnabled": True, "directAccessGrantsEnabled": False, "implicitFlowEnabled": False,
        "redirectUris": redirects.split(), "webOrigins": ["+"],
        # Back-channel logout (set by the tests through the helper) is sent
        # only by a client that is not front-channel, Keycloak 26's default.
        "frontchannelLogout": False,
        "attributes": {"post.logout.redirect.uris": "##".join([postlogout, postlogout.rstrip("/")]),
                       "backchannel.logout.session.required": "true",
                       "backchannel.logout.revoke.offline.tokens": "false"},
        # The groups claim, by name only (full path off), in every token.
        "protocolMappers": [{"name": "groups", "protocol": "openid-connect", "protocolMapper": "oidc-group-membership-mapper",
                             "config": {"full.path": "false", "claim.name": "groups", "id.token.claim": "true",
                                        "access.token.claim": "true", "userinfo.token.claim": "true"}}],
    })
    users = []
    for name, verified, groups in PEOPLE:
        p = password()
        # First and last names: Keycloak's user profile asks for them, and
        # without them the first sign-in stops at "update your profile".
        call("POST", r + "/users", tok, {
            "username": name, "email": f"{name}@example.org", "emailVerified": verified, "enabled": True,
            "firstName": name.capitalize(), "lastName": "Example", "requiredActions": [],
            "credentials": [{"type": "password", "value": p, "temporary": False}],
            "groups": ["/" + g for g in groups]})
        users.append(f"{name}:{p}")
    print(f"export IDP_TEST_ISSUER={base}/realms/hearth IDP_TEST_CLIENT_ID=hearth IDP_TEST_CLIENT_SECRET={client_secret}")
    print(f"export IDP_TEST_USERS='{' '.join(users)}'")


def zitadel(base, pat, redirects, postlogout):
    # The setup user's token may take a moment to be accepted after start.
    for _ in range(60):
        try:
            call("GET", base + "/auth/v1/users/me", pat)
            break
        except SystemExit:
            time.sleep(1)
    else:
        raise SystemExit("the setup token was never accepted")
    m = base + "/management/v1"
    proj = call("POST", m + "/projects", pat, {"name": "hearth", "projectRoleAssertion": True})["id"]
    for g in GROUPS:
        call("POST", f"{m}/projects/{proj}/roles", pat, {"roleKey": g, "displayName": g})
    made = call("POST", f"{m}/projects/{proj}/apps/oidc", pat, {
        "name": "hearth", "redirectUris": redirects.split(), "responseTypes": ["OIDC_RESPONSE_TYPE_CODE"],
        "grantTypes": ["OIDC_GRANT_TYPE_AUTHORIZATION_CODE", "OIDC_GRANT_TYPE_REFRESH_TOKEN"],
        "appType": "OIDC_APP_TYPE_WEB", "authMethodType": "OIDC_AUTH_METHOD_TYPE_BASIC",
        "accessTokenType": "OIDC_TOKEN_TYPE_JWT", "accessTokenRoleAssertion": True,
        "idTokenRoleAssertion": True, "idTokenUserinfoAssertion": True,
        "postLogoutRedirectUris": [postlogout, postlogout.rstrip("/")],
        # devMode: plain http redirect URIs are allowed.
        "devMode": True})
    users = []
    for name, verified, roles in PEOPLE:
        p = password()
        u = call("POST", base + "/v2/users/human", pat, {
            "username": name,
            "profile": {"givenName": name.capitalize(), "familyName": "Example"},
            "email": {"email": f"{name}@example.org", "isVerified": verified},
            "password": {"password": p, "changeRequired": False}})
        if roles:
            call("POST", f"{m}/users/{u['userId']}/grants", pat, {"projectId": proj, "roleKeys": roles})
        users.append(f"{name}:{p}")
    print(f"export IDP_TEST_ISSUER={base} IDP_TEST_CLIENT_ID={made['clientId']} IDP_TEST_CLIENT_SECRET={made['clientSecret']}")
    print(f"export IDP_TEST_USERS='{' '.join(users)}'")


if __name__ == "__main__":
    kind, base, cred, redirects, postlogout = sys.argv[1:6]
    (keycloak if kind == "keycloak" else zitadel)(base.rstrip("/"), cred, redirects, postlogout)
