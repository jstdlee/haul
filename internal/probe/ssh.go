package probe

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// dial connects to host:port with a timeout.
func dial(host string, port int, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), timeout)
}

// readSSHBanner reads the first server line and validates it as an SSH
// protocol banner ("SSH-2.0-..." or the legacy "SSH-1.99-...").
func readSSHBanner(conn net.Conn, timeout time.Duration) (string, error) {
	conn.SetReadDeadline(time.Now().Add(timeout))
	r := bufio.NewReader(conn)
	line, err := r.ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read banner: %w", err)
	}
	return ParseSSHBanner(strings.TrimRight(line, "\r\n"))
}

// ParseSSHBanner validates a server banner line and returns the trimmed
// banner (e.g. "SSH-2.0-OpenSSH_9.6p1").
func ParseSSHBanner(line string) (string, error) {
	line = strings.TrimRight(line, "\r\n")
	if len(line) > 255 {
		return "", fmt.Errorf("banner too long (%d bytes)", len(line))
	}
	if !strings.HasPrefix(line, "SSH-2.0-") && !strings.HasPrefix(line, "SSH-1.99-") {
		return "", fmt.Errorf("not an SSH-2.0 banner: %q", truncate(line, 64))
	}
	return line, nil
}

// probeSFTP attempts a real ssh connection with key auth and requests the
// sftp subsystem. Host key checking is skipped (detection probe, not a
// transport). Any failure surfaces as a clean error.
func probeSFTP(spec RemoteSpec, timeout time.Duration) error {
	keyPath := expandTilde(spec.Key)
	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		return fmt.Errorf("read key %s: %w", keyPath, err)
	}
	signer, err := ssh.ParsePrivateKey(keyData)
	if err != nil {
		return fmt.Errorf("parse key %s: %w", keyPath, err)
	}
	cfg := &ssh.ClientConfig{
		User:            spec.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // detection probe only
		Timeout:         timeout,
	}
	client, err := ssh.Dial("tcp", net.JoinHostPort(spec.Host, fmt.Sprint(spec.Port)), cfg)
	if err != nil {
		return fmt.Errorf("ssh dial: %w", err)
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("ssh session: %w", err)
	}
	defer sess.Close()

	// Request the sftp subsystem; a working server answers the SFTP
	// INIT exchange — we only read the first few bytes of any reply.
	if err := sess.RequestSubsystem("sftp"); err != nil {
		return fmt.Errorf("request subsystem sftp: %w", err)
	}
	return nil
}

func expandTilde(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return home + p[1:]
		}
	}
	return p
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
