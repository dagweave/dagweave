# The smtp stand-in takes mail over implicit TLS and lists what it received on an HTTP port.
import base64
import json
import socketserver
import ssl
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MAIL = []


class Smtp(socketserver.StreamRequestHandler):
    def say(self, line):
        self.wfile.write(line.encode() + b"\r\n")
        self.wfile.flush()

    def handle(self):
        msg = {"user": "", "from": "", "to": [], "data": ""}
        self.say("220 stand-in ESMTP")
        while True:
            line = self.rfile.readline().decode("utf-8", "replace").strip()
            if not line:
                return
            cmd = line.upper()
            if cmd.startswith("EHLO") or cmd.startswith("HELO"):
                self.wfile.write(b"250-stand-in\r\n250 AUTH PLAIN LOGIN\r\n")
                self.wfile.flush()
            elif cmd.startswith("AUTH PLAIN"):
                words = line.split()
                if len(words) > 2:
                    cred = words[2]
                else:
                    self.say("334 ")
                    cred = self.rfile.readline().decode("utf-8", "replace").strip()
                parts = base64.b64decode(cred).split(b"\0")
                msg["user"] = parts[1].decode()
                self.say("235 ok")
            elif cmd.startswith("AUTH LOGIN"):
                self.say("334 VXNlcm5hbWU6")
                msg["user"] = base64.b64decode(self.rfile.readline().strip()).decode()
                self.say("334 UGFzc3dvcmQ6")
                self.rfile.readline()
                self.say("235 ok")
            elif cmd.startswith("MAIL FROM"):
                msg["from"] = line.split(":", 1)[1].strip()
                self.say("250 ok")
            elif cmd.startswith("RCPT TO"):
                msg["to"].append(line.split(":", 1)[1].strip())
                self.say("250 ok")
            elif cmd == "DATA":
                self.say("354 go ahead")
                body = []
                while True:
                    row = self.rfile.readline().decode("utf-8", "replace")
                    if row.strip() == "." or not row:
                        break
                    body.append(row)
                msg["data"] = "".join(body)
                MAIL.append(dict(msg))
                self.say("250 queued")
            elif cmd == "QUIT":
                self.say("221 bye")
                return
            else:
                self.say("250 ok")


class Listing(BaseHTTPRequestHandler):
    def do_GET(self):
        data = json.dumps(MAIL).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True


# A throwaway self-signed certificate for this stand-in only; the toolbox image has no openssl to make one at start.
PEM = """-----BEGIN CERTIFICATE-----
MIIDATCCAemgAwIBAgIUPrvTSUj6fmaRoVHtdIMt2ncCVbEwDQYJKoZIhvcNAQEL
BQAwDzENMAsGA1UEAwwEc210cDAgFw0yNjExMDMxNTM4NDFaGA8yMTI2MTAxMDE1
Mzg0MVowDzENMAsGA1UEAwwEc210cDCCASIwDQYJKoZIhvcNAQEBBQADggEPADCC
AQoCggEBAJH0wJrbYj4YWnD1xH2KKjVcUBnKps/O66urkWVjeJL+5NGAhJpPt03b
3SjADTIHhug85uGiRNqkw3Ng6cIHdQ6Ufmd2fUtOwaR9nzsDh2iQUfXAb2iRKCbB
8Ndjx1facdw91ID/glOOCqk1zuqG3raOi4nUZCiJ5XoM38AkAdtAWSwfV35HwBH1
fPSz7HI9LRWXfLWslKBizSBiYD8JHmacCSkp9e+xPscidcbzqYlbPMioNoI+VrMB
ww4Hnegvp7dh6osTLvWoY5OhuNnIwQKL4D431rzxFnODZbt9kMEZ7P8ChY121ExS
wc7DAIbezI02SNZEqeJetpRBLaxT4nECAwEAAaNTMFEwHQYDVR0OBBYEFKJlkA8/
axiDJ/JjGgpLqsHulM69MB8GA1UdIwQYMBaAFKJlkA8/axiDJ/JjGgpLqsHulM69
MA8GA1UdEwEB/wQFMAMBAf8wDQYJKoZIhvcNAQELBQADggEBAEbQnulVvfEg2OAg
YybggWtnQNxcjyOwySP86gHQjuOcImbbXq/fyUew71Hd5/0C2513Z25saAMOMIpp
vwKbRCfSjX9Cfdx5Wg19aIF1Pt8Upj78f7TBEy1uJrZWAs856CuqTjG8kUTE8M/O
S11LmdyKGWjcThI3EQlXWHTVX5a/cGCgySMN7K4Tk0a/Y+tZMSbyvWSIj9TUgGn7
TzcGNuJWpUtB70gG78aTDO0oCZNpRZmnQIklvNMh1yaT+mj53nB3bzi5HRdTaRjW
cLA8untbxB9qpyfOebidif3oQB/m3R0FXsjnxTBIyo5hIGBll5VS27Oulq0155j1
sYFHsTQ=
-----END CERTIFICATE-----
-----BEGIN PRIVATE KEY-----
MIIEvAIBADANBgkqhkiG9w0BAQEFAASCBKYwggSiAgEAAoIBAQCR9MCa22I+GFpw
9cR9iio1XFAZyqbPzuurq5FlY3iS/uTRgISaT7dN290owA0yB4boPObhokTapMNz
YOnCB3UOlH5ndn1LTsGkfZ87A4dokFH1wG9okSgmwfDXY8dX2nHcPdSA/4JTjgqp
Nc7qht62jouJ1GQoieV6DN/AJAHbQFksH1d+R8AR9Xz0s+xyPS0Vl3y1rJSgYs0g
YmA/CR5mnAkpKfXvsT7HInXG86mJWzzIqDaCPlazAcMOB53oL6e3YeqLEy71qGOT
objZyMECi+A+N9a88RZzg2W7fZDBGez/AoWNdtRMUsHOwwCG3syNNkjWRKniXraU
QS2sU+JxAgMBAAECggEAPDuCfoWZmeGH9UTfNSWe/I1fev1P8MNGK36ujmZJ3HO3
LyP31Qyfq1BYCNiUuXg0usNjTmseOhKzm/o7DXjxXDZ4oa7azwitzfmPjBWNPGAO
irnC4CbDKJdxkhmZqs45nbegainHeT7NdH4BqXRGFZVmzVbqjHY3zrHgZpUVdQqN
ybJJTFfNYNlherivrKNP2UnaAakJyuSNGQjvYJBLk51F7qYSn+jVQhvQDOOrje62
5y/LKId3v59qUm6bjsz/k/fEodCq4iTPabt0UaA2CcjWyLPfnB/j8fyDBOgT4DcV
9mYjbRnHq8O06Q9gi/gFfMiiF+GQMb41coUQ6W/PBwKBgQDNl2uaROi58suXt6Nc
XDD8IE4BdkYqhoJRkDuLLox75zitFSVE0ve3MLSQQO/6bUeBF5GRUROEphuhN0Qf
veZgDqu8OuImG4AYPtCjHk8z/8Ibi5IQV9H+F6rQxelkPtrNYtfUSBFuKBvuq9j3
RnkMwESLfmdb5eopaRzwHQsSRwKBgQC1viHMtpXCz5gNXKi445Kjx2CX7ZgCcdil
MkgeX/x4W6D3NGxsCG5X5WZHsX4B8kBHjixI8omSlBMbsUfjJiijoZSw4BCUg1yD
2rU6M8bUocIXVhUoW8ihsMpD5HzlPDwyaw3M82TtiTZoF8jldFHqJEgXD+a7SVXR
3f9TVwFJhwKBgGVxLm3LTI3byCtPODLtZloxUmwUQODgx9KY+VhemoDUgTmd8mq4
MfRY+u8mq4KEg0CmMXRjbd8I2x88FsgWumJxOrnA0C9/aEAOVoH2BZyhuNRAlMyt
mHbolKc40EVfYjTvbZFYEgmpjsbAUmkIg9gP0oKF11gX5OeT7uxnWDwnAoGAF/iP
9LRQZHWFFJ4YEurROJDfiKpp1ki1znQnVvpKDoXnYTOk6UrjYux65RHgENmm6Mkz
xhtXUeH98zUayjcKPSretcWX6j65QRrjtF2H6Bu9wd40xDH28Hyk8Pd+Ea40MmI0
W8fuk/X5GxmoAbup4jwO1hvezu0JSLkDKDbdkJkCgYA8LOe7ths/L9oVxvCfVOyn
YFnXathHlirlR2b5kcnGO1feIeBM+nCnAPBDqUMTlVaXYpGmF0LvrF1zXTgtg+6G
9XP0kznwbzXZBC8JR9zihCFhYW5wbf6PJzISmaYJSoC1Xfe2g84anmYblVkzqLsq
s+GxIa6k15erVSnpRQroDA==
-----END PRIVATE KEY-----
"""
with open("/tmp/smtp.pem", "w") as f:
    f.write(PEM)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain("/tmp/smtp.pem")
smtps = Server(("0.0.0.0", 465), Smtp)
smtps.socket = ctx.wrap_socket(smtps.socket, server_side=True)
threading.Thread(target=smtps.serve_forever, daemon=True).start()
ThreadingHTTPServer(("0.0.0.0", 8080), Listing).serve_forever()
