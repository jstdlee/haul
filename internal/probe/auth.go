// Authenticated probes layered on top of the reachability checks:
// real ssh key/password auth, sftp subsystem via password auth, and an
// authenticated smbclient session. External commands only — ssh,
// sshpass, smbclient — each probed independently and never leaking the
// secret into argv-visible output beyond what the tool itself demands
// (smbclient's -U user%pass, see the comment in probeSMBAuth).
package probe

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// AuthResult is the outcome of one authenticated probe. Every status is
// "ok" | "failed" | "untested"; "untested" always carries a Reason.
type AuthResult struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func untested(reason string) AuthResult { return AuthResult{Status: "untested", Reason: reason} }

func probeOK(detail string) AuthResult  { return AuthResult{Status: "ok", Detail: detail} }
func probeFail(detail string) AuthResult {
	return AuthResult{Status: "failed", Detail: detail}
}

// lookPath is a var so tests can stub the PATH search.
var lookPath = exec.LookPath

// runProbe executes argv with extra env entries and an optional stdin
// payload under a wall-clock timeout. Returns exit code (124 = our
// timeout, 127 = launch failure), stdout and stderr SEPARATELY — the
// sftp probe reads a binary reply from stdout and must not have the
// ssh client's stderr (host-key warnings etc.) shift its byte offsets.
// Var so tests can stub the runner.
var runProbe = func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	var outBuf, errBuf bytes.Buffer
	if len(stdin) > 0 {
		// Write the stdin payload and hold the pipe open for a short
		// grace period: closing it immediately races the server's
		// reply (observed with OpenSSH sftp: EOF swallowed the VERSION
		// packet before it was read).
		pr, pw, err := os.Pipe()
		if err != nil {
			return 127, "", err.Error()
		}
		cmd.Stdin = pr
		pw.Write(stdin)
		go func() {
			time.Sleep(1200 * time.Millisecond) // verified empirically: 500ms can still race
			pw.Close()
		}()
		defer pr.Close()
	}
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	stdout, stderr := outBuf.String(), errBuf.String()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return 124, stdout, "timed out after " + timeout.String()
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), stdout, stderr
		}
		return 127, stdout, err.Error()
	}
	return 0, stdout, stderr
}

// redact scrubs secret values out of any text that may reach the check
// output (tool stderr can echo fragments; the smbclient password rides
// on argv, so its tool output must never repeat it).
func redact(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "<redacted>")
		}
	}
	return s
}

// lastLine returns the last non-empty line of out, capped for detail.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			if len(s) > 200 {
				return s[:200] + "…"
			}
			return s
		}
	}
	return ""
}

// effectiveAuth mirrors config.Remote.EffectiveAuth (kept local so the
// probe package stays free of config dependencies).
func effectiveAuth(spec RemoteSpec) string {
	switch spec.Auth {
	case "key", "password":
		return spec.Auth
	}
	if spec.Key != "" {
		return "key"
	}
	return "password"
}

// probeSSHAuth runs one authenticated ssh round-trip (`ssh … true`).
// Key auth uses BatchMode (never prompts); password auth shells out
// through sshpass with the password in the SSHPASS env var — never in
// argv. Missing tooling degrades to "untested" with a reason.
func probeSSHAuth(spec RemoteSpec, timeout time.Duration) AuthResult {
	secret := spec.Password
	switch effectiveAuth(spec) {
	case "key":
		if spec.Key == "" {
			return untested("no key configured")
		}
		if _, err := lookPath("ssh"); err != nil {
			return untested("ssh not installed")
		}
		argv := []string{"ssh", "-p", strconv.Itoa(spec.Port),
			"-i", expandTilde(spec.Key),
			"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "StrictHostKeyChecking=no",
			spec.User + "@" + spec.Host, "true"}
		exit, sout, serr := runProbe(argv, nil, timeout, nil)
		out := redact(sout+"\n"+serr, secret)
		if exit == 0 {
			return probeOK("key auth accepted by " + spec.User + "@" + spec.Host)
		}
		return probeFail(lastLine(out))
	default: // password
		if spec.Password == "" {
			return untested("no password material (vault unreadable or secret unset)")
		}
		if _, err := lookPath("sshpass"); err != nil {
			return untested("sshpass not installed")
		}
		argv := []string{"sshpass", "-e", "ssh", "-p", strconv.Itoa(spec.Port),
			"-o", "ConnectTimeout=5", "-o", "StrictHostKeyChecking=no",
			spec.User + "@" + spec.Host, "true"}
		exit, sout, serr := runProbe(argv, []string{"SSHPASS=" + spec.Password}, timeout, nil)
		out := redact(sout+"\n"+serr, secret)
		if exit == 0 {
			return probeOK("password auth accepted by " + spec.User + "@" + spec.Host)
		}
		return probeFail(lastLine(out))
	}
}

// probeSFTPAuth verifies the sftp subsystem with password auth over an
// external ssh client (key auth goes through probeSFTP's Go ssh
// library). ok = the server answered the SFTP INIT exchange.
func probeSFTPAuth(spec RemoteSpec, timeout time.Duration) AuthResult {
	if spec.Password == "" {
		return untested("no password material (vault unreadable or secret unset)")
	}
	if _, err := lookPath("sshpass"); err != nil {
		return untested("sshpass not installed")
	}
	argv := []string{"sshpass", "-e", "ssh", "-p", strconv.Itoa(spec.Port),
		"-o", "ConnectTimeout=5", "-o", "StrictHostKeyChecking=accept-new",
		spec.User + "@" + spec.Host, "-s", "sftp"}
	// A real SFTP client sends SSH_FXP_INIT first: uint32 length=5, byte
	// type=1 (SSH_FILEXFER_INIT), uint32 client version=3. Some servers
	// only send their VERSION reply after seeing it.
	initPkt := []byte{0x00, 0x00, 0x00, 0x05, 0x01, 0x00, 0x00, 0x00, 0x03}
	exit, stdout, stderr := runProbe(argv, []string{"SSHPASS=" + spec.Password}, timeout, initPkt)
	_ = redact(stderr, spec.Password) // stderr may carry host-key noise; never returned raw
	if isSFTPReply(stdout) {
		return probeOK(fmt.Sprintf("sftp subsystem answered (protocol v%d)", stdout[4]))
	}
	if exit == 0 || strings.Contains(stderr, "closed") {
		return untested("sftp channel opened but no version reply (server may not expose sftp)")
	}
	out := redact(stdout+"\n"+stderr, spec.Password)
	return probeFail(lastLine(out))
}

// isSFTPReply checks for an SFTP INIT/VERSION reply: a length-prefixed
// packet whose 5th byte is the protocol version (2 or 3 in practice).
func isSFTPReply(out string) bool {
	if len(out) >= 5 && out[4] >= 1 && out[4] <= 6 {
		return true
	}
	// Fallback: scan for an SSH_FILEXFER_VERSION byte (2) whose 4-byte
	// big-endian length prefix matches the remaining bytes.
	for i := 4; i < len(out); i++ {
		if out[i] != 2 {
			continue
		}
		if n := binary.BigEndian.Uint32([]byte(out[i-4 : i])); int(n) == len(out)-i-1 {
			return true
		}
	}
	return false
}

// probeSMBAuth opens an authenticated smbclient session and lists
// shares (`smbclient -L //host -p 445 -U 'user%pw' -m SMB3`).
//
// NOTE: the password rides on argv as user%pass — smbclient's only
// scripted interface (no env/stdin mode for -L sessions). It never
// reaches haul's output: the probe result is redacted via redact().
func probeSMBAuth(spec RemoteSpec, timeout time.Duration) AuthResult {
	if spec.User == "" {
		return untested("no user configured")
	}
	if spec.Password == "" {
		return untested("no password material (vault unreadable or secret unset)")
	}
	if _, err := lookPath("smbclient"); err != nil {
		return untested("smbclient not installed")
	}
	port := spec.smbPort()
	argv := []string{"smbclient", "-L", "//" + spec.Host, "-p", strconv.Itoa(port),
		"-U", spec.User + "%" + spec.Password, "-m", "SMB3"}
	exit, sout, serr := runProbe(argv, nil, timeout, nil)
	out := redact(sout+"\n"+serr, spec.Password)
	if exit == 0 {
		return probeOK("smb session established, share list received")
	}
	return probeFail(lastLine(out))
}
