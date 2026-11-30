#!/usr/bin/env python3
"""Make the two test accounts (ada, bob) on a throwaway Hearth and an app
password for each, as a person would in Settings. Writes the logins to a
JSON file (mode 600) for clients.py; prints nothing secret.

    setup_hearth.py URL ADMIN_PASSWORD_FILE OUT_JSON
"""
import http.cookiejar
import json
import os
import secrets
import sys
import urllib.request

url, admin_pw_file, out = sys.argv[1:]


class Browser:
    """One signed-in browser: cookies and the CSRF token."""

    def __init__(self):
        self.jar = http.cookiejar.CookieJar()
        self.op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))
        self.csrf = ""

    def call(self, path, body):
        req = urllib.request.Request(url + "/api/v1" + path, data=json.dumps(body).encode(), method="POST",
                                     headers={"Content-Type": "application/json", "Origin": url, "X-CSRF-Token": self.csrf})
        out = json.load(self.op.open(req))
        if isinstance(out, dict) and out.get("csrf"):
            self.csrf = out["csrf"]
        return out

    def signin(self, login, password):
        self.call("/auth/signin", {"login": login, "password": password})
        self.call("/auth/confirm", {"password": password})


admin_pw = open(admin_pw_file).read().strip()
admin = Browser()
admin.signin("admin", admin_pw)
logins = {}
for name, display in (("ada", "Ada Lovelace"), ("bob", "Bob Builder")):
    pw = secrets.token_urlsafe(18)
    admin.call("/admin/users", {"username": name, "email": name + "@example.org", "displayName": display, "password": pw})
    b = Browser()
    b.signin(name, pw)
    ap = b.call("/me/app-passwords", {"name": "dav client tests"})
    logins[name] = {"user": name, "password": ap["secret"], "email": name + "@example.org"}

fd = os.open(out, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w") as f:
    json.dump(logins, f)
print("accounts ready:", ", ".join(logins))
