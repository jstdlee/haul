package probe

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// stubs for lookPath/runProbe (restore after each test)
func stubTools(t *testing.T, tools map[string]bool, runner func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string)) {
	t.Helper()
	origLook, origRun := lookPath, runProbe
	t.Cleanup(func() { lookPath, runProbe = origLook, origRun })
	lookPath = func(name string) (string, error) {
		if tools[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	if runner != nil {
		runProbe = runner
	}
}

// --- auth-path selection -------------------------------------------------------------

func TestSSHAuthPathSelection(t *testing.T) {
	base := RemoteSpec{Name: "n", Host: "h", Port: 22, User: "u"}

	// key auth, key missing → untested
	stubTools(t, map[string]bool{"ssh": true}, nil)
	if r := probeSSHAuth(base, time.Second); r.Status != "untested" || r.Reason == "" {
		t.Errorf("key-missing = %+v", r)
	}

	// key auth, ssh missing → untested with reason
	stubTools(t, map[string]bool{}, nil)
	if r := probeSSHAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Key: "~/.ssh/k"}, time.Second); r.Status != "untested" {
		t.Errorf("ssh-missing = %+v", r)
	}

	// key auth, ssh present, runner ok → ok
	stubTools(t, map[string]bool{"ssh": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		if argv[0] != "ssh" || !strings.Contains(strings.Join(argv, " "), "BatchMode=yes") {
			t.Errorf("key argv = %v", argv)
		}
		return 0, "", ""
	})
	if r := probeSSHAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Key: "~/.ssh/k"}, time.Second); r.Status != "ok" {
		t.Errorf("key auth = %+v", r)
	}

	// password auth, no sshpass → untested, exact reason
	stubTools(t, map[string]bool{"ssh": true}, nil)
	r := probeSSHAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Password: "pw"}, time.Second)
	if r.Status != "untested" || r.Reason != "sshpass not installed" {
		t.Errorf("password no-sshpass = %+v", r)
	}

	// password auth, sshpass present → runner gets SSHPASS env, not argv
	stubTools(t, map[string]bool{"sshpass": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		if argv[0] != "sshpass" || argv[1] != "-e" {
			t.Errorf("password argv = %v", argv)
		}
		if strings.Contains(strings.Join(argv, " "), "pw") {
			t.Errorf("password leaked into argv: %v", argv)
		}
		found := false
		for _, e := range env {
			if strings.HasPrefix(e, "SSHPASS=") {
				found = true
			}
		}
		if !found {
			t.Errorf("SSHPASS env missing: %v", env)
		}
		return 0, "", ""
	})
	if r := probeSSHAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Password: "pw"}, time.Second); r.Status != "ok" {
		t.Errorf("password auth = %+v", r)
	}

	// password auth, wrong password → failed with redacted output
	stubTools(t, map[string]bool{"sshpass": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		return 255, "Permission denied (secret-pw)\n", ""
	})
	r = probeSSHAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Password: "secret-pw"}, time.Second)
	if r.Status != "failed" {
		t.Errorf("wrong password = %+v", r)
	}
	if strings.Contains(r.Detail, "secret-pw") {
		t.Errorf("password not redacted in failed detail: %q", r.Detail)
	}

	// no password material → untested
	stubTools(t, map[string]bool{"sshpass": true}, nil)
	if r := probeSSHAuth(RemoteSpec{Host: "h", Port: 22, User: "u"}, time.Second); r.Status != "untested" || r.Reason == "" {
		t.Errorf("no material = %+v", r)
	}
}

func TestSMBAuthPathSelection(t *testing.T) {
	// no material → untested
	stubTools(t, map[string]bool{"smbclient": true}, nil)
	if r := probeSMBAuth(RemoteSpec{Host: "h", Port: 445, User: "u"}, time.Second); r.Status != "untested" || r.Reason == "" {
		t.Errorf("no password = %+v", r)
	}
	// tool missing → untested
	stubTools(t, map[string]bool{}, nil)
	if r := probeSMBAuth(RemoteSpec{Host: "h", Port: 445, User: "u", Password: "pw"}, time.Second); r.Status != "untested" || r.Reason != "smbclient not installed" {
		t.Errorf("no smbclient = %+v", r)
	}
	// ok path: argv carries user%pass (smbclient's only scripted way)
	stubTools(t, map[string]bool{"smbclient": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		if argv[0] != "smbclient" {
			t.Errorf("argv = %v", argv)
		}
		return 0, "Sharename Type Comment\n", ""
	})
	r := probeSMBAuth(RemoteSpec{Host: "h", Port: 445, User: "u", Password: "pw"}, time.Second)
	if r.Status != "ok" {
		t.Errorf("smb ok path = %+v", r)
	}
	// failed path: output with the password must be redacted
	stubTools(t, map[string]bool{"smbclient": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		return 1, "NT_STATUS_LOGON_FAILURE my-secret-pw\n", ""
	})
	r = probeSMBAuth(RemoteSpec{Host: "h", Port: 445, User: "u", Password: "my-secret-pw"}, time.Second)
	if r.Status != "failed" || strings.Contains(r.Detail, "my-secret-pw") {
		t.Errorf("smb failed path = %+v", r)
	}
}

func TestProbeSFTPAuth(t *testing.T) {
	// no sshpass → untested
	stubTools(t, map[string]bool{}, nil)
	if r := probeSFTPAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Password: "pw"}, time.Second); r.Status != "untested" || r.Reason != "sshpass not installed" {
		t.Errorf("sftp no sshpass = %+v", r)
	}
	// sshpass present, server sends a version packet → ok
	stubTools(t, map[string]bool{"sshpass": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		return 0, "\x00\x00\x00\x1a\x06openssh-extensions", ""
	})
	r := probeSFTPAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Password: "pw"}, time.Second)
	if r.Status != "ok" {
		t.Errorf("sftp version reply = %+v", r)
	}
	// the version line must survive into the result detail
	if !strings.Contains(r.Detail, "v6") {
		t.Errorf("detail = %q, want it to carry the protocol version", r.Detail)
	}
	// the probe must send a real SSH_FXP_INIT request: uint32 len=5,
	// byte type=1, uint32 version=3 (recorded request bytes)
	stubTools(t, map[string]bool{"sshpass": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		want := []byte{0x00, 0x00, 0x00, 0x05, 0x01, 0x00, 0x00, 0x00, 0x03}
		if string(stdin) != string(want) {
			t.Errorf("stdin INIT packet = % x, want % x", stdin, want)
		}
		// a recorded SSH_FXP_VERSION reply: len=5, type=2, version=3
		return 0, "\x00\x00\x00\x05\x02\x00\x00\x00\x03", ""
	})
	if r := probeSFTPAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Password: "pw"}, time.Second); r.Status != "ok" {
		t.Errorf("sftp INIT-exchange reply = %+v", r)
	}
	// exit 0 but no reply → untested (honest: channel opened, no version reply)
	stubTools(t, map[string]bool{"sshpass": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		return 0, "", ""
	})
	if r := probeSFTPAuth(RemoteSpec{Host: "h", Port: 22, User: "u", Password: "pw"}, time.Second); r.Status != "untested" {
		t.Errorf("sftp empty reply = %+v", r)
	}
}

// --- integrated check with fake ssh listener + auth material ---------------------------

func TestCheckRemoteFakeSSHWithAuth(t *testing.T) {
	addr, stop := startFakeListener(t, "SSH-2.0-OpenSSH_9.6p1 haul-fake\r\n")
	defer stop()
	host, port := splitAddr(t, addr)

	stubTools(t, map[string]bool{"sshpass": true}, func(argv []string, env []string, timeout time.Duration, stdin []byte) (int, string, string) {
		// one stub serves both the ssh auth round-trip and the sftp
		// subsystem probe: exit 0 + an SFTP INIT/VERSION packet
		return 0, "\x00\x00\x00\x1a\x03posix-rename@openssh.com", ""
	})
	c := CheckRemote(RemoteSpec{
		Name: "self", Host: host, Port: port, User: "u", Auth: "password", Password: "pw",
	}, 2*time.Second)
	if c.SSHAuth.Status != "ok" {
		t.Errorf("ssh auth = %+v", c.SSHAuth)
	}
	if c.SFTP.Status != "ok" {
		t.Errorf("sftp (password path) = %+v", c.SFTP)
	}
}

func TestCheckRemoteNoMaterialUntested(t *testing.T) {
	addr, stop := startFakeListener(t, "SSH-2.0-OpenSSH_9.6p1 haul-fake\r\n")
	defer stop()
	host, port := splitAddr(t, addr)

	c := CheckRemote(RemoteSpec{Name: "self", Host: host, Port: port}, 2*time.Second)
	if c.SSHAuth.Status != "untested" || c.SSHAuth.Reason == "" {
		t.Errorf("ssh auth (no material) = %+v", c.SSHAuth)
	}
	if c.SFTP.Status != "untested" || c.SFTP.Reason == "" {
		t.Errorf("sftp (no material) = %+v", c.SFTP)
	}
	if c.SMB.Status != "untested" || c.SMB.Reason == "" {
		t.Errorf("smb (no material) = %+v", c.SMB)
	}
}
