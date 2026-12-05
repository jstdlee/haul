#!/usr/bin/env python3
"""Throwaway webhook receiver for the haul demo (M2): prints method,
path, headers and the JSON body of every POST to stdout, answers 200.

Vault-resolved sensitive header values (Authorization, X-Haul-*) are
printed REDACTED (presence + length only) — secret values never reach
the demo transcript."""
import json
from http.server import BaseHTTPRequestHandler, HTTPServer

REDACT_HEADERS = ("authorization", "x-haul-")


class H(BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(n).decode()
        try:
            pretty = json.dumps(json.loads(raw), indent=2)
        except Exception:
            pretty = raw
        print(f"RECEIVED {self.command} {self.path}", flush=True)
        for k, v in self.headers.items():
            low = k.lower()
            if any(low == r or low.startswith(r) for r in REDACT_HEADERS):
                print(f"  header {k}: <resolved from vault, {len(v)} chars, redacted>", flush=True)
            else:
                print(f"  header {k}: {v}", flush=True)
        print("  body:", flush=True)
        for line in pretty.splitlines():
            print("    " + line, flush=True)
        print("-" * 40, flush=True)
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"received":true}')

    def log_message(self, *a):  # silence default access log
        pass


if __name__ == "__main__":
    HTTPServer(("127.0.0.1", 8999), H).serve_forever()
