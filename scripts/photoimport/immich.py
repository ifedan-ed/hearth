"""A small client for the throwaway Immich of the importer's test
(scripts/test-photoimport.sh): sign-in, JSON calls and uploads, standard
library only. Never pointed at a real Immich."""

import json
import mimetypes
import os
import urllib.error
import urllib.request
import uuid


class Immich:
    def __init__(self, base, token=None, key=None):
        self.base, self.token, self.key = base.rstrip("/"), token, key

    def _headers(self):
        h = {}
        if self.token:
            h["Authorization"] = "Bearer " + self.token
        if self.key:
            h["x-api-key"] = self.key
        return h

    def call(self, method, path, body=None, raw=False):
        h = self._headers()
        data = None
        if body is not None:
            data, h["Content-Type"] = json.dumps(body).encode(), "application/json"
        req = urllib.request.Request(self.base + "/api" + path, data=data, headers=h, method=method)
        try:
            with urllib.request.urlopen(req, timeout=600) as r:
                b = r.read()
                return b if raw else (json.loads(b) if b else None)
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"{method} {path}: {e.code} {e.read().decode()[:300]}") from None

    def upload(self, path, name, created):
        """Uploads a file as name, taken (created) at an ISO time."""
        bnd = uuid.uuid4().hex
        parts = []
        for k, v in {"fileCreatedAt": created, "fileModifiedAt": created, "filename": name}.items():
            parts.append(f'--{bnd}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode())
        ct = mimetypes.guess_type(name)[0] or "application/octet-stream"
        with open(path, "rb") as f:
            parts.append(f'--{bnd}\r\nContent-Disposition: form-data; name="assetData"; filename="{name}"\r\n'
                         f'Content-Type: {ct}\r\n\r\n'.encode() + f.read() + b"\r\n")
        parts.append(f"--{bnd}--\r\n".encode())
        h = self._headers()
        h["Content-Type"] = "multipart/form-data; boundary=" + bnd
        req = urllib.request.Request(self.base + "/api/assets", data=b"".join(parts), headers=h, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=600) as r:
                return json.loads(r.read())
        except urllib.error.HTTPError as e:
            raise RuntimeError(f"upload {name}: {e.code} {e.read().decode()[:300]}") from None

    def search_all(self, filt=None, people=False):
        """Every asset the search filter matches."""
        out, body = [], {"size": 1000, "withExif": True, "withPeople": people, "withStacked": True,
                         "orderBy": {"field": "fileCreatedAt", "direction": "asc"}, "filter": filt or {}}
        while True:
            res = self.call("POST", "/search/metadata", body)["assets"]
            out += res["items"]
            if not res["nextCursor"] or not res["items"]:
                return out
            body["cursor"] = res["nextCursor"]


def login(base, email, password):
    r = Immich(base).call("POST", "/auth/login", {"email": email, "password": password})
    return Immich(base, token=r["accessToken"])
