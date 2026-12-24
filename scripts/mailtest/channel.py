#!/usr/bin/env python3
"""The channel between a throwaway Hearth Mail and the Hearth a test serves.

  channel.py front <folder>                       in a container of its own on
                                                  the Docker bridge: what the
                                                  mail server is told is Hearth
  channel.py host  <folder> <addr> <port> <port>  on the host's network: to the
                                                  test's channel and DAV ports

Hearth Mail signs every mailbox in through Hearth: it keeps no password
of its own. The test mailboxes (MAIL_TEST_USERS) belong to no person in
any Hearth, and most tests serve no channel at all, so the front says yes
to exactly those logins with their passwords: a file per login in
<folder>/users with the password in it. A test that makes a mailbox on
the server and signs in to it adds a file (web/e2e/mail.ts signInAs,
internal/testenv MailLogin). Every other request goes on, unchanged, to the Hearth the
running test serves, and 503 when there is none.

The two halves meet at Unix sockets in the folder both mount, so nothing
needs to come in from the Docker bridge to the host, which a host's
firewall may drop (ufw on the test machine).

Started by scripts/mail-server.sh; only the standard library.
"""
import http.client
import json
import os
import socket
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

CHANNEL, DAV = 8081, 8082


def pipe(a, b):
    """Copies what a sends to b until a ends."""
    try:
        while data := a.recv(65536):
            b.sendall(data)
    except OSError:
        pass
    try:
        b.shutdown(socket.SHUT_WR)
    except OSError:
        pass


def join(conn, dial):
    """One connection joined to the one dial() opens."""
    try:
        other = dial()
    except OSError:
        conn.close()
        return
    back = threading.Thread(target=pipe, args=(other, conn), daemon=True)
    back.start()
    pipe(conn, other)
    back.join()
    conn.close()
    other.close()


def serve(listener, dial):
    while True:
        conn, _ = listener.accept()
        threading.Thread(target=join, args=(conn, dial), daemon=True).start()


def unix(path):
    s = socket.socket(socket.AF_UNIX)
    s.connect(path)
    return s


class UnixHTTP(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__("hearth", timeout=60)
        self.path = path

    def connect(self):
        self.sock = unix(self.path)
        self.sock.settimeout(self.timeout)


class Front(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    folder = ""

    def log_message(self, *args):
        pass

    def answer(self, status, headers, body):
        self.send_response_only(status)
        for name, value in headers:
            if name.lower() not in ("connection", "transfer-encoding", "content-length", "keep-alive"):
                self.send_header(name, value)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def test_mailbox(self, body):
        """The login, when this asks about a test mailbox's own password."""
        if self.command != "POST" or self.path != "/internal/mail/auth":
            return None
        with open(f"{self.folder}/key") as f:
            if self.headers.get("Authorization") != "Bearer " + f.read().strip():
                return None
        try:
            asked = json.loads(body)
            login = str(asked["login"]).lower()
            if "/" in login:
                return None
            with open(f"{self.folder}/users/{login}") as f:
                return login if f.read() == asked["secret"] else None
        except (OSError, ValueError, KeyError, TypeError):
            return None

    def handle_any(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if login := self.test_mailbox(body):
            yes = json.dumps({"account": login, "scopes": ["mail"]}).encode()
            return self.answer(200, [("Content-Type", "application/json")], yes)
        try:
            up = UnixHTTP(f"{self.folder}/channel.sock")
            up.request(self.command, self.path, body or None, {k: v for k, v in self.headers.items() if k.lower() != "content-length"})
            res = up.getresponse()
            self.answer(res.status, res.getheaders(), res.read())
            up.close()
        except (OSError, http.client.HTTPException):
            self.answer(503, [("Content-Type", "application/json")], b'{"error":"no_hearth"}')

    do_GET = do_POST = do_PUT = do_DELETE = handle_any


def main():
    role, folder = sys.argv[1], sys.argv[2]
    if role == "front":
        Front.folder = folder
        dav = socket.create_server(("0.0.0.0", DAV))
        threading.Thread(target=serve, args=(dav, lambda: unix(f"{folder}/dav.sock")), daemon=True).start()
        ThreadingHTTPServer(("0.0.0.0", CHANNEL), Front).serve_forever()
    os.umask(0)
    addr, ports = sys.argv[3], {"channel": int(sys.argv[4]), "dav": int(sys.argv[5])}
    threads = []
    for name, port in ports.items():
        s = socket.socket(socket.AF_UNIX)
        s.bind(f"{folder}/{name}.sock")
        s.listen(64)
        threads.append(threading.Thread(target=serve, args=(s, lambda port=port: socket.create_connection((addr, port), timeout=60))))
    for t in threads:
        t.start()


if __name__ == "__main__":
    main()
