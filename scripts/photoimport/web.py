"""Small HTTP helpers for the photo importer's test (scripts/test-photoimport.sh):
calls to Hearth's API with a session. Standard library only."""

import base64
import json
import urllib.error
import urllib.request


class Server:
    """One Hearth account, with Basic auth until signin() gives it a
    cookie session for the API."""

    def __init__(self, base, user, secret):
        self.base, self.user, self.secret = base.rstrip("/"), user, secret
        self.cookie, self.csrf = None, None

    def call(self, method, path, body=None, headers=None, ok=(200, 201, 204, 207)):
        h = {"Accept": "application/json"}
        if self.cookie:  # a session replaces the password
            h["Cookie"] = self.cookie
            h["X-CSRF-Token"] = self.csrf
            h["Origin"] = self.base
        else:
            h["Authorization"] = "Basic " + base64.b64encode(f"{self.user}:{self.secret}".encode()).decode()
        h.update(headers or {})
        if isinstance(body, str):
            body = body.encode()
        req = urllib.request.Request(self.base + path, data=body, method=method, headers=h)
        try:
            with urllib.request.urlopen(req, timeout=600) as r:
                status, data, hdrs = r.status, r.read(), r.headers
        except urllib.error.HTTPError as e:
            status, data, hdrs = e.code, e.read(), e.headers
        if ok and status not in ok:
            raise RuntimeError(f"{method} {path}: {status} {data[:300]!r}")
        return status, data, hdrs

    def json(self, method, path, obj=None, ok=(200, 201)):
        body = json.dumps(obj) if obj is not None else None
        _, data, _ = self.call(method, path, body, {"Content-Type": "application/json"}, ok)
        return json.loads(data) if data else None

    def signin(self, password):
        """A Hearth session (cookie and CSRF token) for its API."""
        req = urllib.request.Request(self.base + "/api/v1/auth/signin", method="POST",
                                     data=json.dumps({"login": self.user, "password": password}).encode(),
                                     headers={"Content-Type": "application/json", "Origin": self.base})
        with urllib.request.urlopen(req) as r:
            self.cookie = "; ".join(c.split(";")[0] for c in r.headers.get_all("Set-Cookie"))
            self.csrf = json.loads(r.read())["csrf"]
