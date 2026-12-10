#!/usr/bin/env python3
"""Set up a throwaway Hearth Mail (or upstream Inbuxa, or Stalwart) for Hearth's mail tests.

  setup.py bootstrap <url> <recovery-password> [<postgres-host> <postgres-password>]
                                                  prints "user:secret" of the admin
  setup.py populate  <url> <user:secret> <redirect URIs> [<Hearth's address>]
                                                  prints export lines; the address
                                                  becomes an allowed one (x:AllowedIp)

Only the standard library, run with python3 -I by scripts/mail-server.sh.
The accounts and passwords are made up here and live as long as the
container does.
"""
import base64
import json
import os
import secrets
import sys
import time
import urllib.error
import urllib.request


class Jmap:
    def __init__(self, base, user, password):
        self.base = base.rstrip("/")
        self.auth = "Basic " + base64.b64encode(f"{user}:{password}".encode()).decode()
        session = self.get("/jmap/session")
        # The admin API's capability is the server's own name: Hearth
        # Mail's, or another server's this script is pointed at on purpose
        # (upstream Inbuxa, Stalwart).
        self.admin_cap = next((c for c in ("urn:hearth-mail:jmap", "urn:inbuxa:jmap", "urn:stalwart:jmap") if c in session["capabilities"]), None)
        self.using = ["urn:ietf:params:jmap:core"] + ([self.admin_cap] if self.admin_cap else [])

    def get(self, path):
        req = urllib.request.Request(self.base + path, headers={"Authorization": self.auth})
        with urllib.request.urlopen(req, timeout=30) as r:
            return json.load(r)

    def call(self, name, args):
        body = {"using": self.using, "methodCalls": [[name, args, "0"]]}
        req = urllib.request.Request(self.base + "/jmap/", data=json.dumps(body).encode(), method="POST",
                                     headers={"Authorization": self.auth, "Content-Type": "application/json"})
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                res = json.load(r)["methodResponses"][0]
        except urllib.error.HTTPError as e:
            raise SystemExit(f"{name}: HTTP {e.code}: {e.read()[:400]!r}")
        if res[0] == "error":
            raise SystemExit(f"{name}: {res[1]}")
        for key in ("notCreated", "notUpdated"):
            if res[1].get(key):
                raise SystemExit(f"{name}: {res[1][key]}")
        return res[1]


def bootstrap(url, password, pg_host=None, pg_password=None):
    j = Jmap(url, "admin", password)
    # Hearth Mail names the host serverHostname; Stalwart 1.0 defaultHostname.
    names = [k for k in j.call("x:Bootstrap/get", {"ids": None})["list"][0] if k in ("serverHostname", "defaultHostname")]
    setup = {names[0] if names else "serverHostname": "mail.example.org", "defaultDomain": "example.org",
             "requestTlsCertificate": False, "generateDkimKeys": False}
    # The store: PostgreSQL for everything when a host is given, as
    # Hearth Mail is built and run (its README, "Stores"; the same object
    # its tools/hearth/smoke.py bootstraps with). scripts/mail-server.sh
    # always gives one: Hearth Mail refuses to start on RocksDB with
    # ActiveSync on. Without one (scripts/mailtest/ci-image.sh, a
    # Stalwart image baked ahead of time) the server keeps its own.
    if pg_host:
        setup["dataStore"] = {"@type": "PostgreSql", "host": pg_host, "port": 5432, "database": "hearth_mail",
                              "authUsername": "hearth_mail", "authSecret": {"@type": "Value", "secret": pg_password}}
        # Its log on stdout, as smoke.py sets it: `docker logs` then has
        # what the server did (mail-server.sh's fail() shows its tail);
        # left alone it writes to a file in the throwaway data folder.
        setup["tracer"] = {"@type": "Stdout", "level": "info", "ansi": False}
    r = j.call("x:Bootstrap/set", {"update": {"singleton": setup}})
    a = r["updated"]["singleton"]
    print(f"{a['username']}:{a['secret']}")


def populate(url, admin, redirects, hearth_address=None):
    user, secret = admin.split(":", 1)
    # The configured server can take a moment to accept its new admin.
    for _ in range(40):
        try:
            j = Jmap(url, user, secret)
            break
        except urllib.error.HTTPError:
            time.sleep(0.5)
    else:
        raise SystemExit("the admin never signed in")
    domain = j.call("x:Domain/query", {})["ids"][0]
    users = []
    create = {}
    for n in ("test1", "test2", "test3"):
        # MAIL_TEST_FIXED_PASSWORDS: known passwords, for the CI image
        # (scripts/mailtest/ci-image.sh), which is a throwaway too.
        pw = f"{n}-ci-password" if os.environ.get("MAIL_TEST_FIXED_PASSWORDS") else secrets.token_urlsafe(18)
        users.append(f"{n}@example.org:{pw}")
        create[n] = {"@type": "User", "name": n, "domainId": domain, "description": f"Test {n[-1]}",
                     "credentials": {"0": {"@type": "Password", "secret": pw}},
                     "roles": {"@type": "User"}, "permissions": {"@type": "Inherit"}, "quotas": {},
                     "aliases": {}, "memberGroupIds": {}, "encryptionAtRest": {"@type": "Disabled"}}
    j.call("x:Account/set", {"create": create})
    # Plain IMAP (143) and submission (587) on loopback, for the IMAP
    # connector's tests through Hearth: the server's own listeners are
    # implicit TLS with a certificate for a made-up name.
    # Best effort: a server whose admin API differs (Stalwart 1.0) runs
    # without them, and the IMAP tests skip. On Hearth Mail
    # scripts/mail-server.sh takes their absence as a failure.
    plain = True
    try:
        existing = {l.get("name") for l in j.call("x:NetworkListener/get", {"ids": None}).get("list", [])}
        for name, proto, port in (("imap-plain", "imap", 143), ("submission-plain", "smtp", 587)):
            if name not in existing:
                j.call("x:NetworkListener/set", {"create": {"l": {"name": name, "protocol": proto,
                                                                  "bind": {f"0.0.0.0:{port}": True}, "tlsImplicit": False}}})
    except SystemExit as e:
        print(f"# no plain IMAP and submission listeners: {e}", file=sys.stderr)
        plain = False
    client = "hearth-test"
    uris = {u: True for u in redirects.split()}
    try:
        j.call("x:OAuthClient/set", {"create": {"c": {"clientId": client, "description": "Hearth tests",
                                                      "redirectUris": uris}}})
    except SystemExit as e:
        # A server without registered clients still serves every other test.
        print(f"# no OAuth client: {e}", file=sys.stderr)
        client = ""
    # An API key of the admin, for Hearth's mailbox provisioning
    # (internal/mailprov: the management API with a Bearer key).
    token = ""
    try:
        r = j.call("x:ApiKey/set", {"create": {"k": {"description": "Hearth tests", "permissions": {"@type": "Inherit"}}}})
        token = r["created"]["k"].get("secret", "")
    except SystemExit as e:
        print(f"# no API key: {e}", file=sys.stderr)
    # Hearth's address, allowed (x:AllowedIp) as on a live Hearth Mail:
    # its retries for mailboxes removed on the server never block it.
    # Best effort like the parts above: a server without the object runs
    # without it, and on Hearth Mail scripts/mail-server.sh takes that as
    # a failure. Not given (scripts/mailtest/ci-image.sh, the upstream CI
    # image), nothing is allowed.
    allowed = False
    if hearth_address:
        try:
            j.call("x:AllowedIp/set", {"create": {"h": {"address": hearth_address, "reason": "Hearth"}}})
            allowed = True
        except SystemExit as e:
            print(f"# Hearth's address not allowed: {e}", file=sys.stderr)
    print(f"export MAIL_TEST_USERS='{' '.join(users)}' MAIL_TEST_OAUTH_CLIENT={client} MAIL_TEST_ADMIN_TOKEN='{token}'")
    if plain:
        print("# plain-listeners")
    if allowed:
        print("# allowed-hearth")


if __name__ == "__main__":
    if sys.argv[1] == "bootstrap":
        if len(sys.argv) not in (4, 6):
            raise SystemExit("usage: setup.py bootstrap <url> <recovery-password> [<postgres-host> <postgres-password>]")
        bootstrap(*sys.argv[2:])
    else:
        if len(sys.argv) not in (5, 6):
            raise SystemExit("usage: setup.py populate <url> <admin> <redirects> [<hearth-address>]")
        populate(*sys.argv[2:])
