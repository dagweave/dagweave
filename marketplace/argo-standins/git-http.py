# The git stand-in speaks smart HTTP by handing each request to git upload-pack or receive-pack.
import base64
import gzip
import os
import subprocess
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = "/srv"
WANT = "Basic " + base64.b64encode(b"ci:ci-pass").decode()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def send_body(self, status, ctype, data, extra=()):
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-cache")
        for k, v in extra:
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def body(self):
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            out = b""
            while True:
                size = int(self.rfile.readline().split(b";")[0], 16)
                if size == 0:
                    self.rfile.readline()
                    break
                out += self.rfile.read(size)
                self.rfile.readline()
        else:
            out = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if self.headers.get("Content-Encoding") == "gzip":
            out = gzip.decompress(out)
        return out

    def route(self):
        path, _, query = self.path.partition("?")
        for tail in ("/info/refs", "/git-upload-pack", "/git-receive-pack"):
            if path.endswith(tail):
                repo = path[: -len(tail)].strip("/")
                return repo, tail, query
        return None, None, query

    def allowed(self, repo, tail, query):
        pushing = tail == "/git-receive-pack" or "service=git-receive-pack" in query
        if repo.startswith("private/") or pushing:
            return self.headers.get("Authorization") == WANT
        return True

    def serve(self, service, repo, data, advertise):
        env = dict(os.environ, GIT_PROTOCOL=self.headers.get("Git-Protocol", ""))
        cmd = ["git", service[4:], "--stateless-rpc"] + (["--advertise-refs"] if advertise else []) + [os.path.join(ROOT, repo)]
        done = subprocess.run(cmd, input=data, capture_output=True, env=env)
        return done.stdout

    def handle_any(self):
        path = self.path.partition("?")[0]
        if path.startswith("/files/"):
            # Chart archives and the like: a flat directory, served as it is.
            name = os.path.join(ROOT, "files", os.path.basename(path))
            if os.path.isfile(name):
                with open(name, "rb") as f:
                    return self.send_body(200, "application/gzip", f.read())
            return self.send_body(404, "text/plain", b"not found")
        repo, tail, query = self.route()
        if repo is None or not os.path.isdir(os.path.join(ROOT, repo)):
            self.body()
            return self.send_body(404, "text/plain", b"not found")
        if not self.allowed(repo, tail, query):
            self.body()
            return self.send_body(401, "text/plain", b"unauthorized", [("WWW-Authenticate", 'Basic realm="git"')])
        if tail == "/info/refs":
            service = dict(p.split("=", 1) for p in query.split("&") if "=" in p).get("service", "")
            if service not in ("git-upload-pack", "git-receive-pack"):
                return self.send_body(403, "text/plain", b"smart protocol only")
            head = b"# service=" + service.encode() + b"\n"
            pkt = ("%04x" % (len(head) + 4)).encode() + head + b"0000"
            return self.send_body(200, "application/x-%s-advertisement" % service, pkt + self.serve(service, repo, b"", True))
        service = tail[1:]
        return self.send_body(200, "application/x-%s-result" % service, self.serve(service, repo, self.body(), False))

    do_GET = do_POST = handle_any

    def log_message(self, *args):
        pass


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
