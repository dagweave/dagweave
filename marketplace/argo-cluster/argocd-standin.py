# A stand-in for the Argo CD API calls that `argocd app diff`, `app sync` and `app wait` make over grpc-web.
# It answers with one Application that is out of sync until a Sync request arrives, logs every request as one
# line on stdout (the test reads that log), and keeps no other state.
import json
import struct
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

state = {"synced": False}


def varint(n):
    out = bytearray()
    while True:
        b = n & 0x7F
        n >>= 7
        if n:
            out.append(b | 0x80)
        else:
            out.append(b)
            return bytes(out)


def ld(field, data):
    if isinstance(data, str):
        data = data.encode()
    return varint(field << 3 | 2) + varint(len(data)) + data


def vi(field, n):
    return varint(field << 3) + varint(n)


def read_fields(buf):
    i, out = 0, {}
    while i < len(buf):
        key = 0
        shift = 0
        while True:
            b = buf[i]
            i += 1
            key |= (b & 0x7F) << shift
            shift += 7
            if not b & 0x80:
                break
        field, wire = key >> 3, key & 7
        if wire == 0:
            v = 0
            shift = 0
            while True:
                b = buf[i]
                i += 1
                v |= (b & 0x7F) << shift
                shift += 7
                if not b & 0x80:
                    break
            out[field] = v
        elif wire == 2:
            n = 0
            shift = 0
            while True:
                b = buf[i]
                i += 1
                n |= (b & 0x7F) << shift
                shift += 7
                if not b & 0x80:
                    break
            out[field] = buf[i:i + n].decode("utf-8", "replace")
            i += n
        elif wire == 1:
            i += 8
        elif wire == 5:
            i += 4
        else:
            break
    return out


def timestamp(seconds):
    return vi(1, seconds)


def application(name):
    meta = ld(1, name) + ld(3, "argocd")
    spec = ld(1, ld(1, "https://git.invalid/app.git") + ld(2, "manifests") + ld(4, "HEAD")) + \
        ld(2, ld(1, "https://kubernetes.default.svc") + ld(2, "default")) + ld(3, "default")
    if state["synced"]:
        op = ld(1, ld(1, vi(2, 0))) + ld(2, "Succeeded") + ld(3, "successfully synced") + \
            ld(6, timestamp(1760000000)) + ld(7, timestamp(1760000005))
        status = ld(2, ld(1, "Synced")) + ld(3, ld(1, "Healthy")) + ld(6, timestamp(1760000010)) + ld(7, op)
    else:
        status = ld(2, ld(1, "OutOfSync")) + ld(3, ld(1, "Healthy")) + ld(6, timestamp(1760000010))
    return ld(1, meta) + ld(2, spec) + ld(3, status)


def managed_resources():
    target = {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "web", "namespace": "default"},
              "spec": {"replicas": 3}}
    live = {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "web", "namespace": "default"},
            "spec": {"replicas": 1}}
    item = ld(1, "apps") + ld(2, "Deployment") + ld(3, "default") + ld(4, "web") + \
        ld(5, json.dumps(target)) + ld(6, json.dumps(live)) + ld(9, json.dumps(live)) + ld(10, json.dumps(target)) + vi(12, 1)
    return ld(1, item)


def frame(payload):
    return b"\x00" + struct.pack(">I", len(payload)) + payload


def trailers(status=0, message=""):
    t = ("grpc-status: %d\r\ngrpc-message: %s\r\n" % (status, message)).encode()
    return b"\x80" + struct.pack(">I", len(t)) + t


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(n) if n else b""
        msg = read_fields(body[5:]) if len(body) > 5 else {}
        # The CLI posts to /application.ApplicationService/Get, so the package prefix is dropped.
        rpc = self.path.rsplit("/", 2)[-2].rsplit(".", 1)[-1] + "/" + self.path.rsplit("/", 1)[-1]
        name = msg.get(1, "") if isinstance(msg.get(1), str) else ""
        line = {"rpc": rpc, "name": name, "synced": state["synced"]}
        if rpc == "ApplicationService/Sync":
            line["prune"] = bool(msg.get(4, 0))
            line["revision"] = msg.get(2, "")
            state["synced"] = True
        print(json.dumps(line), flush=True)
        if rpc == "ApplicationService/Get":
            out = application(name or "app")
        elif rpc == "ApplicationService/Sync":
            out = application(name or "app")
        elif rpc == "ApplicationService/ManagedResources":
            out = managed_resources()
        else:
            out = b""
        data = frame(out) + trailers()
        self.send_response(200)
        self.send_header("Content-Type", "application/grpc-web+proto")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        data = b"ok"
        self.send_response(200)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *a):
        pass


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", int(sys.argv[1]) if len(sys.argv) > 1 else 8080), Handler).serve_forever()
