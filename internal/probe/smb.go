package probe

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// Minimal SMB2 (NetBIOS-less wrapper) negotiate client for reachability
// detection: we send an SMB2 NEGOTIATE request and parse the dialect the
// server picked from the response. Garbage responses are errors, never
// panics.

var smbDialects = []uint16{0x0202, 0x0210, 0x0300, 0x0302}

var smbDialectNames = map[uint16]string{
	0x0202: "SMB 2.0.2",
	0x0210: "SMB 2.1",
	0x0300: "SMB 3.0",
	0x0302: "SMB 3.0.2",
	0x0307: "SMB 3.0.2 (0x0307)", // unofficial but seen in the wild
	0x0310: "SMB 3.1.0",
	0x0311: "SMB 3.1.1",
	0x02FF: "no common dialect",
}

// NegotiateRequest builds a full SMB-over-NetBIOS NEGOTIATE message
// (4-byte length + 64-byte SMB2 header + negotiate body).
func NegotiateRequest(dialects []uint16) []byte {
	// negotiate body: StructureSize(2) DialectCount(2) SecurityMode(2)
	// Reserved(2) Capabilities(4) ClientGuid(16) Dialects(2*n)
	body := make([]byte, 16+2*len(dialects))
	binary.LittleEndian.PutUint16(body[0:], 36)    // StructureSize
	binary.LittleEndian.PutUint16(body[2:], uint16(len(dialects)))
	binary.LittleEndian.PutUint16(body[4:], 1)     // SecurityMode: signing enabled
	binary.LittleEndian.PutUint32(body[8:], 0)     // Capabilities
	for i, d := range dialects {
		binary.LittleEndian.PutUint16(body[16+2*i:], d)
	}

	hdr := make([]byte, 64)
	copy(hdr[0:], "\xFESMB")                       // ProtocolId
	binary.LittleEndian.PutUint16(hdr[4:], 64)     // StructureSize
	binary.LittleEndian.PutUint16(hdr[12:], 0)     // Command: NEGOTIATE
	binary.LittleEndian.PutUint16(hdr[16:], 1)     // Credits
	binary.LittleEndian.PutUint64(hdr[24:], 1)     // MessageId

	msg := append(hdr, body...)
	full := make([]byte, 4+len(msg))
	binary.BigEndian.PutUint32(full, uint32(len(msg)))
	copy(full[4:], msg)
	return full
}

// ParseSMBDialectResponse extracts the negotiated dialect from a server
// NEGOTIATE response (4-byte NetBIOS length + SMB2 header + body).
func ParseSMBDialectResponse(resp []byte) (string, error) {
	// strip the 4-byte NetBIOS length prefix if present
	if len(resp) >= 4 && binary.BigEndian.Uint32(resp[:4]) == uint32(len(resp)-4) {
		resp = resp[4:]
	}
	if len(resp) < 4 || string(resp[1:4]) != "SMB" {
		return "", fmt.Errorf("not an SMB response: %q", truncate(fmt.Sprintf("%x", resp), 48))
	}
	if resp[0] != 0xFE {
		// SMB1 ("FFSMB") reply — negotiable but very old; report it.
		if resp[0] == 0xFF {
			return "SMB1", nil
		}
		return "", fmt.Errorf("unknown SMB protocol id 0x%02x", resp[0])
	}
	// SMB2: header is 64 bytes; negotiate response body starts there.
	// Body: StructureSize(2) SecurityMode(2) DialectRevision(2) ...
	if len(resp) < 64+6 {
		return "", errors.New("SMB2 negotiate response truncated")
	}
	rev := binary.LittleEndian.Uint16(resp[68 : 68+2])
	name, ok := smbDialectNames[rev]
	if !ok {
		return fmt.Sprintf("SMB 0x%04x", rev), nil
	}
	return name, nil
}

// negotiateSMB performs the request/response cycle over conn.
func negotiateSMB(conn net.Conn, timeout time.Duration) (string, error) {
	conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(NegotiateRequest(smbDialects)); err != nil {
		return "", fmt.Errorf("smb write: %w", err)
	}
	buf := make([]byte, 4096)
	n, err := io.ReadAtLeast(conn, buf, 70)
	if err != nil {
		if n > 0 {
			return ParseSMBDialectResponse(buf[:n])
		}
		return "", fmt.Errorf("smb read: %w", err)
	}
	return ParseSMBDialectResponse(buf[:n])
}
