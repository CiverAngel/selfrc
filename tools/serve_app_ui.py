"""Serve the controller app UI for a desktop preview (demo data, no phone).

    python -I tools/serve_app_ui.py [port]

Files come from controller/ui/ first, then internal/web/static/ (app.css,
theme.js), the same set the Android build copies into the APK.
Open http://127.0.0.1:8766/?demo=list (or ?demo=empty, or no query for the
login flow).
"""
import http.server
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DIRS = [os.path.join(ROOT, "controller", "ui"), os.path.join(ROOT, "internal", "web", "static")]


class Handler(http.server.SimpleHTTPRequestHandler):
    def translate_path(self, path):
        name = path.split("?", 1)[0].split("#", 1)[0].lstrip("/") or "index.html"
        name = os.path.normpath(name)
        if name.startswith("..") or os.path.isabs(name):
            return os.path.join(DIRS[0], "__nope__")
        for d in DIRS:
            p = os.path.join(d, name)
            if os.path.isfile(p):
                return p
        return os.path.join(DIRS[0], name)

    def end_headers(self):
        self.send_header("Cache-Control", "no-store")
        super().end_headers()


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else int(os.environ.get("PORT", "8766"))
    http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
