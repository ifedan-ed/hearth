"""Small HTTP helpers for the importer's test (scripts/test-ncimport.sh):
Basic-auth WebDAV/OCS calls to the throwaway Nextcloud, and Hearth's API
and DAV. Standard library only."""

import base64
import json
import os
import urllib.error
import urllib.parse
import urllib.request
import xml.etree.ElementTree as ET

NS = {"d": "DAV:", "oc": "http://owncloud.org/ns", "nc": "http://nextcloud.org/ns",
      "cal": "urn:ietf:params:xml:ns:caldav", "card": "urn:ietf:params:xml:ns:carddav",
      "cs": "http://calendarserver.org/ns/", "x": "http://apple.com/ns/ical/"}


class Server:
    """One account on one server, with Basic auth (and optionally a
    cookie session for Hearth's API)."""

    def __init__(self, base, user, secret):
        self.base, self.user, self.secret = base.rstrip("/"), user, secret
        self.cookie, self.csrf = None, None

    def call(self, method, path, body=None, headers=None, ok=(200, 201, 204, 207), basic=True):
        h = {"OCS-APIRequest": "true", "Accept": "application/json"}
        if basic and not self.cookie:  # a session replaces the password
            h["Authorization"] = "Basic " + base64.b64encode(f"{self.user}:{self.secret}".encode()).decode()
        if self.cookie:
            h["Cookie"] = self.cookie
            h["X-CSRF-Token"] = self.csrf
            h["Origin"] = self.base
        h.update(headers or {})
        if isinstance(body, str):
            body = body.encode()  # bytes, or an iterable of bytes (streamed)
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

    def put_file(self, path, src, mtime=None, length=None):
        """PUT a file: bytes, or the path of a file on disk (streamed)."""
        h = {"Content-Type": "application/octet-stream"}
        if mtime:
            h["X-OC-Mtime"] = str(int(mtime))
        if isinstance(src, bytes):
            return self.call("PUT", path, src, h)
        h["Content-Length"] = str(os.path.getsize(src))

        def pieces():
            with open(src, "rb") as f:
                while chunk := f.read(1 << 20):
                    yield chunk
        return self.call("PUT", path, pieces(), h)

    def propfind(self, path, props, depth=1):
        body = ('<?xml version="1.0"?><d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" '
                'xmlns:nc="http://nextcloud.org/ns" xmlns:cal="urn:ietf:params:xml:ns:caldav" '
                'xmlns:cs="http://calendarserver.org/ns/" xmlns:x="http://apple.com/ns/ical/"><d:prop>'
                + props + "</d:prop></d:propfind>")
        _, data, _ = self.call("PROPFIND", path, body, {"Depth": str(depth), "Content-Type": "application/xml"}, (207,))
        out = []
        for r in ET.fromstring(data).findall("d:response", NS):
            href = urllib.parse.unquote(r.find("d:href", NS).text)
            props = {}
            for ps in r.findall("d:propstat", NS):
                if " 200" not in ps.find("d:status", NS).text:
                    continue
                for p in ps.find("d:prop", NS):
                    props[p.tag] = p
            out.append((href, props))
        return out

    def signin(self, password):
        """A Hearth session (cookie and CSRF token) for its API."""
        req = urllib.request.Request(self.base + "/api/v1/auth/signin", method="POST",
                                     data=json.dumps({"login": self.user, "password": password}).encode(),
                                     headers={"Content-Type": "application/json", "Origin": self.base})
        with urllib.request.urlopen(req) as r:
            self.cookie = "; ".join(c.split(";")[0] for c in r.headers.get_all("Set-Cookie"))
            self.csrf = json.loads(r.read())["csrf"]


def esc(path):
    return urllib.parse.quote(path, safe="/")


def tag(ns, local):
    return "{" + NS[ns] + "}" + local
