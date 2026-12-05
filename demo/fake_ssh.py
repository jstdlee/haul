#!/usr/bin/env python3
"""Fake sshd for the haul demo (M2 remotes check): answers every
connection with an SSH-2.0 banner on 127.0.0.1:2222."""
import socketserver


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        self.request.sendall(b"SSH-2.0-OpenSSH_9.6p1 haul-demo-fake\r\n")
        try:
            self.request.recv(1024)
        except OSError:
            pass


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True


if __name__ == "__main__":
    Server(("127.0.0.1", 2222), Handler).serve_forever()
