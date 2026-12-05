// Authenticated probes layered on top of the reachability checks:
// real ssh key/password auth, sftp subsystem via password auth, and an
// authenticated smbclient session. External commands only — ssh,
// sshpass, smbclient — each probed independently and never leaking the
// secret into argv-visible output beyond what the tool itself demands
// (smbclient's -U user%pass, see the comment in probeSMBAuth).
package probe

import (
	"context"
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

// runProbe executes argv with extra env entries under a wall-clock
// timeout. Returns the exit code (124 = our timeout, 127 = launch
// failure) and the combined output. Var so tests can stub the runner.
var runProbe = func(argv []string, env []string, timeout time.Duration) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return 124, fmt.Sprintf("timed out after %s", timeout)
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode(), string(out)
		}
		return 127, err.Error()
	}
	return 0, string(out)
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
		exit, out := runProbe(argv, nil, timeout)
		out = redact(out, secret)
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
		exit, out := runProbe(argv, []string{"SSHPASS=" + spec.Password}, timeout)
		out = redact(out, secret)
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
		"-o", "ConnectTimeout=5", "-o", "StrictHostKeyChecking=no",
		spec.User + "@" + spec.Host, "-s", "sftp"}
	exit, out := runProbe(argv, []string{"SSHPASS=" + spec.Password}, timeout)
	out = redact(out, spec.Password)
	if exit == 0 && isSFTPReply(out) {
		return probeOK(fmt.Sprintf("sftp subsystem answered (protocol v%d)", out[4]))
	}
	if exit == 0 {
		return probeFail("no sftp version reply")
	}
	return probeFail(lastLine(out))
}

// isSFTPReply checks for an SFTP INIT/VERSION reply: a length-prefixed
// packet whose 5th byte is the protocol version (2 or 3 in practice).
func isSFTPReply(out string) bool {
	return len(out) >= 5 && out[4] >= 1 && out[4] <= 6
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
	exit, out := runProbe(argv, nil, timeout)
	out = redact(out, spec.Password)
	if exit == 0 {
		return probeOK("smb session established, share list received")
	}
	return probeFail(lastLine(out))
}
