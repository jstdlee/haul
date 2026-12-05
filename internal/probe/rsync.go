package probe

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"time"
)

// readRsyncGreeting reads the rsync daemon greeting line ("@RSYNCD: x.y")
// from an rsyncd TCP connection.
func readRsyncGreeting(conn net.Conn, timeout time.Duration) (string, error) {
	conn.SetReadDeadline(time.Now().Add(timeout))
	r := bufio.NewReader(conn)
	line, err := r.ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read greeting: %w", err)
	}
	return ParseRsyncGreeting(strings.TrimRight(line, "\r\n"))
}

// ParseRsyncGreeting validates a greeting line and returns the protocol
// version (e.g. "31.0").
func ParseRsyncGreeting(line string) (string, error) {
	line = strings.TrimRight(line, "\r\n")
	if len(line) > 255 {
		return "", fmt.Errorf("greeting too long (%d bytes)", len(line))
	}
	if !strings.HasPrefix(line, "@RSYNCD") {
		return "", fmt.Errorf("not an @RSYNCD greeting: %q", truncate(line, 64))
	}
	if v, ok := strings.CutPrefix(line, "@RSYNCD:"); ok {
		return strings.TrimSpace(v), nil
	}
	return "", nil // bare "@RSYNCD" greeting (older daemons)
}
