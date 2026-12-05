#!/usr/bin/env python3
"""Fake rsync daemon for the haul demo (M2 remotes check): answers every
connection with an @RSYNCD greeting on 127.0.0.1:873."""
import socketserver


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        self.request.sendall(b"@RSYNCD: 31.0 haul-demo-fake\r\n")
        try:
            self.request.recv(1024)
        except OSError:
            pass


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True


if __name__ == "__main__":
    Server(("127.0.0.1", 873), Handler).serve_forever()
