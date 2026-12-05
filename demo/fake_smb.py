#!/usr/bin/env python3
"""Fake SMB2 server for the haul demo (M2 remotes check): reads one
request and answers with a canned SMB2 NEGOTIATE response choosing
dialect 0x0302 (SMB 3.0.2). Listens on 127.0.0.1:445."""
import socketserver
import struct

# 4-byte NetBIOS length + 64-byte SMB2 header ("FESMB") + negotiate body
# (StructureSize=65, SecurityMode=1, DialectRevision=0x0302, pad)
BODY = struct.pack("<HHH", 65, 1, 0x0302) + b"\x00" * 20
HDR = b"\xfeSMB" + b"\x00" * 60
MSG = HDR + BODY
PKT = struct.pack(">I", len(MSG)) + MSG


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        try:
            self.request.recv(4096)
            self.request.sendall(PKT)
        except OSError:
            pass


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True


if __name__ == "__main__":
    Server(("127.0.0.1", 445), Handler).serve_forever()
