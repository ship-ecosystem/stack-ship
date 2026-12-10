"""Disposable backends for smoke-panel.sh."""

import base64
from datetime import datetime, timezone
import hashlib
import hmac
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import os
import sys
import time
from urllib.request import Request, urlopen


STORAGE_HOST = "silo:9000"
BUCKET_PATH = "/panel-private"
OBJECT_PATH = BUCKET_PATH + "/object.txt"
OBJECT_BODY = b"private panel object"


def s3_headers(method, path, body=b""):
    access_key = os.environ["STACK_SILO_AWS_ACCESS_KEY_ID"]
    secret = os.environ["STACK_SILO_AWS_SECRET_ACCESS_KEY"]
    timestamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    day = timestamp[:8]
    hashed_body = hashlib.sha256(body).hexdigest()
    signed = "host;x-amz-content-sha256;x-amz-date"
    headers = f"host:{STORAGE_HOST}\nx-amz-content-sha256:{hashed_body}\nx-amz-date:{timestamp}\n"
    canonical = "\n".join((method, path, "", headers, signed, hashed_body))
    scope = f"{day}/us-east-1/s3/aws4_request"
    to_sign = "\n".join(("AWS4-HMAC-SHA256", timestamp, scope, hashlib.sha256(canonical.encode()).hexdigest()))
    key = ("AWS4" + secret).encode()
    for part in (day, "us-east-1", "s3", "aws4_request"):
        key = hmac.digest(key, part.encode(), "sha256")
    signature = hmac.new(key, to_sign.encode(), "sha256").hexdigest()
    return {
        "Authorization": f"AWS4-HMAC-SHA256 Credential={access_key}/{scope}, SignedHeaders={signed}, Signature={signature}",
        "X-Amz-Date": timestamp,
        "X-Amz-Content-Sha256": hashed_body,
    }


def seed():
    for path, body in ((BUCKET_PATH, b""), (OBJECT_PATH, OBJECT_BODY)):
        request = Request(
            "http://" + STORAGE_HOST + path, data=body, headers=s3_headers("PUT", path, body), method="PUT",
        )
        with urlopen(request, timeout=10) as response:
            assert response.status == 200


class Backend(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def reply(self, code, body=b"", headers=None):
        self.send_response(code)
        for name, value in (headers or {}).items():
            self.send_header(name, value)
        if code not in (101, 204):
            self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if body:
            self.wfile.write(body)

    def do_GET(self):
        if self.server.server_port == 8080:
            key = self.headers.get("Sec-WebSocket-Key")
            if not key or self.headers.get("Upgrade", "").lower() != "websocket":
                self.reply(200, self.path.encode())
                return
            accept = hashlib.sha1((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()).digest()
            self.reply(101, headers={
                "Upgrade": "websocket",
                "Connection": "Upgrade",
                "Sec-WebSocket-Accept": base64.b64encode(accept).decode(),
                "X-Ship-WebSocket-Path": self.path,
            })
            self.close_connection = True
        elif self.path == "/internal/authorize":
            self.authorize()
        elif self.path == "/whoami":
            self.reply(200, self.headers.get("X-Forwarded-For", "").encode())
        else:
            self.reply(200, b"panel fallback")

    def authorize(self):
        if self.headers.get("Cookie") != "session=approved":
            self.reply(403, b"panel denied")
            return
        if self.headers.get("X-Forwarded-Uri") != "/storage" + OBJECT_PATH or self.headers.get("X-Forwarded-Method") != "GET":
            self.reply(400)
            return
        failure = self.headers.get("X-Smoke-Authorization")
        if failure == "error":
            self.reply(503)
        elif failure == "unsigned":
            self.reply(204)
        elif failure == "timeout":
            time.sleep(4)
            self.close_connection = True
        else:
            self.reply(204, headers=s3_headers("GET", OBJECT_PATH))


if __name__ == "__main__":
    if sys.argv[1] == "seed":
        seed()
    else:
        ThreadingHTTPServer(("0.0.0.0", int(sys.argv[1])), Backend).serve_forever()
