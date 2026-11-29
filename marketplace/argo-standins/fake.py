# The fake stand-in answers HTTP from a route table and keeps every request it gets, so a check can read back what an entry sent.
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROUTES = json.loads(os.environ.get("FAKE_ROUTES", "[]"))
SEEN = []


class Handler(BaseHTTPRequestHandler):
    def reply(self, status, body):
        data = (body if isinstance(body, str) else json.dumps(body)).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def handle_any(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length).decode("utf-8", "replace") if length else ""
        path, _, query = self.path.partition("?")
        if path == "/_requests":
            return self.reply(200, SEEN)
        SEEN.append({"method": self.command, "path": path, "query": query, "body": body,
                     "authorization": self.headers.get("Authorization", "")})
        for r in ROUTES:
            if r["method"] in (self.command, "*") and (path == r["path"] or (r.get("prefix") and path.startswith(r["path"]))):
                return self.reply(r.get("status", 200), r.get("body", {}))
        return self.reply(200, {})

    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = handle_any

    def log_message(self, *args):
        pass


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
