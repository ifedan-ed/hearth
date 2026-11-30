"""A logging proxy in front of the throwaway Immich, for
scripts/test-photoimport.sh: the importer talks to Immich through it, and
every request it makes is written down (method, path, status, bytes),
so the test can prove what reached Immich on the wire: only reads, the
one search, and no original downloaded on a rerun. Standard library
only; it forwards any method, so a writing request would be seen here,
not stopped.

    proxy.py LISTEN_PORT IMMICH_URL LOG_FILE
"""

import http.client
import http.server
import sys
import threading
import urllib.parse

port, target, logfile = int(sys.argv[1]), urllib.parse.urlparse(sys.argv[2]), sys.argv[3]
lock = threading.Lock()


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def forward(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n) if n else None
        conn = http.client.HTTPConnection(target.hostname, target.port, timeout=600)
        headers = {k: v for k, v in self.headers.items() if k.lower() not in ("host", "connection")}
        conn.request(self.command, self.path, body=body, headers=headers)
        res = conn.getresponse()
        self.send_response(res.status)
        for k, v in res.getheaders():
            if k.lower() not in ("connection", "transfer-encoding", "keep-alive"):
                self.send_header(k, v)
        sent = 0
        length = res.getheader("Content-Length")
        if length is None:
            data = res.read()
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            sent = len(data)
        else:
            self.end_headers()
            while True:
                chunk = res.read(1 << 20)
                if not chunk:
                    break
                self.wfile.write(chunk)
                sent += len(chunk)
        conn.close()
        with lock, open(logfile, "a") as f:
            f.write(f"{self.command} {self.path.split('?')[0]} {res.status} {sent}\n")

    do_GET = do_HEAD = do_POST = do_PUT = do_DELETE = do_PATCH = do_OPTIONS = forward


http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
