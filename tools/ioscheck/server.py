"""Harness server for the iOS check (runs on the macOS CI machine, or locally).

    python3 tools/ioscheck/server.py --port 8000 --out build/check

GET /            the real console.html with harness.js loaded before console.js
GET /static/*    internal/web/static/*
GET /fixture.json, /harness.js
GET /probe.html  WebCodecs probe (probe.js): which ways of decoding the fixture work in this browser
POST /report?run=NAME   appends one JSON line to <out>/NAME.jsonl
"""
import argparse
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
STATIC = os.path.join(ROOT, "internal", "web", "static")
TYPES = {".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
         ".json": "application/json", ".png": "image/png", ".svg": "image/svg+xml"}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, default=8000)
    ap.add_argument("--out", default=os.path.join(ROOT, "build", "check"))
    args = ap.parse_args()
    os.makedirs(args.out, exist_ok=True)

    class H(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def send(self, code, body, ctype="text/plain"):
            self.send_response(code)
            self.send_header("Content-Type", ctype)
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            path = urlparse(self.path).path
            if path == "/":
                html = open(os.path.join(STATIC, "console.html"), encoding="utf-8").read()
                tag = '<script src="/static/console.js"></script>'
                if tag not in html:
                    return self.send(500, b"console.js tag not found")
                html = html.replace(tag, '<script src="/harness.js"></script>\n' + tag, 1)
                return self.send(200, html.encode("utf-8"), TYPES[".html"])
            if path in ("/harness.js", "/fixture.json", "/probe.html", "/probe.js"):
                f = os.path.join(HERE, path[1:])
            elif path.startswith("/static/"):
                f = os.path.join(STATIC, os.path.basename(path))
            else:
                return self.send(404, b"not found")
            if not os.path.isfile(f):
                return self.send(404, b"not found")
            self.send(200, open(f, "rb").read(), TYPES.get(os.path.splitext(f)[1], "application/octet-stream"))

        def do_POST(self):
            u = urlparse(self.path)
            run = "".join(c for c in parse_qs(u.query).get("run", ["run"])[0] if c.isalnum() or c in "-_") or "run"
            n = int(self.headers.get("Content-Length") or 0)
            body = self.rfile.read(n).decode("utf-8", "replace").replace("\n", " ")
            with open(os.path.join(args.out, run + ".jsonl"), "a", encoding="utf-8") as fh:
                fh.write(body + "\n")
            self.send(204, b"")

    print("ioscheck server on 127.0.0.1:%d, results in %s" % (args.port, args.out), flush=True)
    ThreadingHTTPServer(("127.0.0.1", args.port), H).serve_forever()


if __name__ == "__main__":
    sys.exit(main())
