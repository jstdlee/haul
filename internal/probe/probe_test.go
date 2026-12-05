package probe

import (
	"bufio"
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"
)

// --- banner / greeting parsers -------------------------------------------------

func TestParseSSHBanner(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"SSH-2.0-OpenSSH_9.6p1\r\n", "SSH-2.0-OpenSSH_9.6p1", false},
		{"SSH-1.99-Old\r\n", "SSH-1.99-Old", false},
		{"HTTP/1.1 200 OK\r\n", "", true},
		{"garbage-without-newline", "", true},
		{"", "", true},
	}
	for _, c := range cases {
		got, err := ParseSSHBanner(c.in)
		if c.wantErr != (err != nil) {
			t.Errorf("ParseSSHBanner(%q) err=%v, wantErr=%v", c.in, err, c.wantErr)
		}
		if !c.wantErr && got != c.want {
			t.Errorf("ParseSSHBanner(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if _, err := ParseSSHBanner("SSH-2.0-" + strings.Repeat("x", 300)); err == nil {
		t.Errorf("oversized banner should be rejected")
	}
}

func TestParseRsyncGreeting(t *testing.T) {
	got, err := ParseRsyncGreeting("@RSYNCD: 31.0 shering\r\n")
	if err != nil || got != "31.0 shering" {
		t.Errorf("got %q %v", got, err)
	}
	if _, err := ParseRsyncGreeting("welcome to my server\n"); err == nil {
		t.Errorf("non-rsync line should fail")
	}
}

func TestNegotiateRequestShape(t *testing.T) {
	req := NegotiateRequest(smbDialects)
	// NetBIOS length prefix must equal the SMB2 message length
	if n := binary.BigEndian.Uint32(req[:4]); int(n) != len(req)-4 {
		t.Fatalf("NB length = %d, message len = %d", n, len(req)-4)
	}
	if string(req[4:8]) != "\xFESMB" {
		t.Fatalf("SMB2 protocol id wrong: % x", req[4:8])
	}
	// dialect count must be present in the body (offset 4(NB)+64+2)
	count := binary.LittleEndian.Uint16(req[4+64+2 : 4+64+4])
	if int(count) != len(smbDialects) {
		t.Fatalf("dialect count = %d, want %d", count, len(smbDialects))
	}
}

// canned SMB2 negotiate response: 4B NB length + 64B SMB2 header + body.
func smb2Response(dialect uint16) []byte {
	body := make([]byte, 26)
	binary.LittleEndian.PutUint16(body[0:], 65) // StructureSize
	binary.LittleEndian.PutUint16(body[2:], 1)  // SecurityMode
	binary.LittleEndian.PutUint16(body[4:], dialect)
	hdr := make([]byte, 64)
	copy(hdr[0:], "\xFESMB")
	msg := append(hdr, body...)
	out := make([]byte, 4+len(msg))
	binary.BigEndian.PutUint32(out, uint32(len(msg)))
	copy(out[4:], msg)
	return out
}

func TestParseSMBDialectResponse(t *testing.T) {
	cases := []struct {
		dialect uint16
		want    string
	}{
		{0x0302, "SMB 3.0.2"},
		{0x0311, "SMB 3.1.1"},
		{0x02FF, "no common dialect"},
		{0x9999, "SMB 0x9999"},
	}
	for _, c := range cases {
		got, err := ParseSMBDialectResponse(smb2Response(c.dialect))
		if err != nil || got != c.want {
			t.Errorf("dialect 0x%04x = %q, %v; want %q", c.dialect, got, err, c.want)
		}
	}
	// garbage responses: error, never panic
	garbage := [][]byte{
		{},
		{0x00},
		[]byte("HTTP/1.1 400 Bad Request\r\n\r\n"),
		smb2Response(0x0302)[:20],              // truncated
		[]byte("\x00\x00\x00\x00\x00\x00\x00"), // zeros
	}
	for i, g := range garbage {
		if _, err := ParseSMBDialectResponse(g); err == nil {
			t.Errorf("garbage[%d] should error", i)
		}
	}
	// SMB1 full header reply (and a truncated SMB1 header, which is still
	// identifiable — the protocol id carries the answer)
	smb1 := append([]byte{0x00, 0x00, 0x00, 0x00}, append([]byte{0xFF, 'S', 'M', 'B'}, make([]byte, 32)...)...)
	binary.BigEndian.PutUint32(smb1[:4], uint32(len(smb1)-4))
	if got, err := ParseSMBDialectResponse(smb1); err != nil || got != "SMB1" {
		t.Errorf("SMB1 = %q %v", got, err)
	}
	if got, _ := ParseSMBDialectResponse([]byte("\xFFSMB")); got != "SMB1" {
		t.Errorf("truncated SMB1 = %q, want SMB1", got)
	}
}

// --- fake listener integration ---------------------------------------------------

// startFakeListener serves one-line-per-connection protocol on 127.0.0.1.
func startFakeListener(t *testing.T, banner string) (addr string, stop func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			if banner != "" {
				conn.Write([]byte(banner))
			}
			// drain briefly, then close (probes close first)
			r := bufio.NewReader(conn)
			r.ReadString('\n')
			conn.Close()
		}
	}()
	return l.Addr().String(), func() { l.Close() }
}

func TestCheckRemoteFakeSSH(t *testing.T) {
	addr, stop := startFakeListener(t, "SSH-2.0-OpenSSH_9.6p1 haul-fake\r\n")
	defer stop()
	host, port := splitAddr(t, addr)

	c := CheckRemote(RemoteSpec{Name: "self", Host: host, Port: port}, 3*time.Second)
	if !c.TCP["ssh"] {
		t.Errorf("tcp ssh should be ok: %+v", c)
	}
	if c.SSHBanner != "SSH-2.0-OpenSSH_9.6p1 haul-fake" {
		t.Errorf("banner = %q", c.SSHBanner)
	}
	if c.SFTP.Status != "untested" || c.SFTP.Reason == "" {
		t.Errorf("sftp = %+v, want untested with reason", c.SFTP)
	}
	if !c.Reachable() {
		t.Errorf("check should be reachable")
	}
	if c.ICMP.Status != "ok" {
		t.Errorf("icmp status = %+v (root container: should ping 127.0.0.1)", c.ICMP)
	}
}

func TestCheckRemoteFakeRsyncAndSMB(t *testing.T) {
	rsyncAddr, stopR := startFakeListener(t, "@RSYNCD: 31.0 haul-fake\r\n")
	defer stopR()
	smbAddr, stopS := serveSMB(t, smb2Response(0x0302))
	defer stopS()

	rh, rp := splitAddr(t, rsyncAddr)
	sh, sp := splitAddr(t, smbAddr)

	// rsync probe against the fake rsyncd (ssh probes the same port and
	// fails the banner check — expected noise in the layered JSON).
	c := CheckRemote(RemoteSpec{Name: "r", Host: rh, Port: rp, RsyncPort: rp}, 3*time.Second)
	if !c.TCP["rsync"] {
		t.Errorf("tcp rsync should be ok: %+v", c)
	}

	c2 := CheckRemote(RemoteSpec{Name: "s", Host: sh, Port: 1, SmbPort: sp}, 3*time.Second)
	if !c2.TCP["smb"] || c2.SmbDialect != "SMB 3.0.2" {
		t.Errorf("smb: %+v dialect=%q", c2.TCP, c2.SmbDialect)
	}
}

// serveSMB creates a fake smb listener that answers any incoming bytes
// with a canned negotiate response; it returns its listen address.
func serveSMB(t *testing.T, resp []byte) (addr string, stop func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 4096)
				if _, err := c.Read(buf); err != nil {
					return
				}
				c.Write(resp)
			}(conn)
		}
	}()
	return l.Addr().String(), func() { l.Close() }
}

func splitAddr(t *testing.T, addr string) (string, int) {
	t.Helper()
	host, portS, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	port, err = net.LookupPort("tcp", portS)
	if err != nil {
		t.Fatal(err)
	}
	return host, port
}

func TestCheckRemoteAllClosed(t *testing.T) {
	// unroutable TEST-NET-1 address: ICMP times out, TCP-22 fallback times
	// out → everything fails, clean JSON, no panic
	c := CheckRemote(RemoteSpec{Name: "dead", Host: "192.0.2.1", Port: 1}, 2*time.Second)
	if c.Reachable() {
		t.Errorf("nothing should be reachable: %+v", c)
	}
	if len(c.Errors) == 0 {
		t.Errorf("errors should be recorded")
	}
	if c.TCP["ssh"] || c.TCP["rsync"] || c.TCP["smb"] {
		t.Errorf("tcp map should be all false: %+v", c.TCP)
	}
	if c.ICMP.Status != "fail" || c.ICMP.Method != "tcp22" {
		t.Errorf("icmp = %+v", c.ICMP)
	}
	if c.SFTP.Status != "untested" {
		t.Errorf("sftp = %+v", c.SFTP)
	}
	if c.SSHBanner != "" || c.SmbDialect != "" {
		t.Errorf("banner/dialect must be empty: %q %q", c.SSHBanner, c.SmbDialect)
	}
}
