package exec

import (
	"fmt"
	"strings"
	"testing"

	"haul/internal/config"
)

var pullSecrets SecretFunc = func(name string) (string, error) {
	switch name {
	case "remote-nas":
		return "S3cr3t-PW", nil
	case "zp":
		return "zp1", nil
	}
	return "", fmt.Errorf("secret %q not found", name)
}

// --- pull argv (key auth) -----------------------------------------------------------

func TestBuildPullKeyAuth(t *testing.T) {
	job := config.Job{
		Name:   "pull-photos",
		Engine: "rsync",
		Source: config.Source{Kind: "ssh", Remote: "nas", Path: "/volume1/photos"},
		Dest:   config.Dest{Kind: "local", Path: "/mnt/usb/photos"},
		Cron:   "* * * * *",
	}
	src := &config.Remote{Name: "nas", Host: "192.168.8.10", Port: 2222, User: "leilei", Key: "~/.ssh/id_ed25519"}
	plan, err := Build(job, nil, src, "", pullSecrets)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(plan.Argv) != 1 {
		t.Fatalf("argv lines = %d", len(plan.Argv))
	}
	line := plan.Argv[0]
	if line[0] != "rsync" {
		t.Fatalf("argv = %v", line)
	}
	// source comes first (pull direction), local dest last
	if line[len(line)-2] != "leilei@192.168.8.10:/volume1/photos" {
		t.Errorf("pull source argv = %v", line)
	}
	if line[len(line)-1] != "/mnt/usb/photos" {
		t.Errorf("pull dest argv = %v", line)
	}
	// wrapper carries the key
	joined := strings.Join(line, " ")
	if !strings.Contains(joined, "-o StrictHostKeyChecking=accept-new -i ") {
		t.Errorf("ssh wrapper missing key: %v", line) // wrapper now carries accept-new first
	}
}

// --- pull argv (password auth via sshpass) -------------------------------------------

func TestBuildPullPasswordAuth(t *testing.T) {
	job := config.Job{
		Name:   "pull-photos",
		Engine: "rsync",
		Source: config.Source{Kind: "ssh", Remote: "nas", Path: "/volume1/photos"},
		Dest:   config.Dest{Kind: "local", Path: "/mnt/usb/photos"},
		Cron:   "* * * * *",
	}
	src := &config.Remote{Name: "nas", Host: "nas.lan", Port: 22, User: "leilei", Password: "vault:remote-nas"}
	plan, err := Build(job, nil, src, "", pullSecrets)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	joined := strings.Join(plan.Argv[0], " ")
	if !strings.Contains(joined, "-e sshpass -e ssh -p 22") {
		t.Errorf("sshpass wrapper missing: %v", plan.Argv[0])
	}
	// the secret never appears in argv or dry-run output
	for _, line := range plan.Argv {
		for _, a := range line {
			if strings.Contains(a, "S3cr3t-PW") {
				t.Fatalf("password leaked into argv: %v", line)
			}
		}
	}
	for _, line := range plan.ArgvForOutput() {
		for _, a := range line {
			if strings.Contains(a, "S3cr3t-PW") {
				t.Fatalf("password leaked into dry-run argv output")
			}
		}
	}
	env := plan.RedactEnv()
	if env["SSHPASS"] != Redacted {
		t.Errorf("SSHPASS not advertised (redacted) in dry-run env: %v", env)
	}
}

// --- push with password auth (dest remote) -------------------------------------------

func TestBuildPushPasswordAuth(t *testing.T) {
	job := config.Job{
		Name:   "push",
		Engine: "rsync",
		Source: config.Source{Path: "/data"},
		Dest:   config.Dest{Kind: "ssh", Remote: "nas", Path: "/backups"},
		Cron:   "* * * * *",
	}
	dst := &config.Remote{Name: "nas", Host: "nas.lan", Port: 22, User: "u", Password: "vault:remote-nas"}
	plan, err := Build(job, dst, nil, "", pullSecrets)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	joined := strings.Join(plan.Argv[0], " ")
	if !strings.Contains(joined, "u@nas.lan:/backups") || !strings.Contains(joined, "sshpass -e ssh") {
		t.Errorf("push password argv wrong: %v", plan.Argv[0])
	}
}

// --- engine guards -------------------------------------------------------------------

func TestBuildRemoteSourceEngineGuards(t *testing.T) {
	sshSrc := config.Source{Kind: "ssh", Remote: "nas", Path: "/p"}
	src := &config.Remote{Name: "nas", Host: "h", Port: 22, User: "u", Key: "~/.ssh/k"}
	{
		// restic still rejects remote sources
		job := config.Job{
			Name:   "x",
			Engine: "restic",
			Source: sshSrc,
			Dest:   config.Dest{Kind: "local", Path: "/out"},
			Cron:   "* * * * *",
		}
		_, err := Build(job, nil, src, "", pullSecrets)
		if err == nil {
			t.Fatalf("restic with remote source should fail")
		}
		if !strings.Contains(err.Error(), "requires a local source") {
			t.Errorf("restic: wrong error: %v", err)
		}
	}
	{
		// zip + remote source is allowed (M3b): tar-stream pack over ssh
		// + transfer, password OPTIONAL. Two argv lines, no secrets in argv.
		job := config.Job{
			Name:   "x",
			Engine: "zip",
			Source: sshSrc,
			Dest:   config.Dest{Kind: "local", Path: "/out"},
			Cron:   "* * * * *",
		}
		plan, err := Build(job, nil, src, "", pullSecrets)
		if err != nil {
			t.Fatalf("zip remote source without password ref should build: %v", err)
		}
		if len(plan.Argv) != 2 {
			t.Fatalf("zip remote argv steps = %d, want 2: %v", len(plan.Argv), plan.Argv)
		}
		pack := strings.Join(plan.Argv[0], " ")
		if !strings.Contains(pack, "tar -czf -") || !strings.Contains(pack, "u@h") {
			t.Errorf("pack argv should stream tar over ssh: %v", plan.Argv[0])
		}
		if plan.Argv[1][0] != "rsync" {
			t.Errorf("transfer step = %v, want rsync", plan.Argv[1])
		}
	}
	{
		// zip remote source + remote DEST is allowed (M3b: pack remote → upload remote)
		dst := &config.Remote{Name: "bak", Host: "bak.lan", Port: 22, User: "u", Key: "~/.ssh/k"}
		job := config.Job{
			Name:           "x",
			Engine:         "zip",
			Source:         sshSrc,
			Dest:           config.Dest{Kind: "ssh", Remote: "bak", Path: "/d"},
			Cron:           "* * * * *",
			ZipPasswordRef: "vault:zp",
		}
		plan, err := Build(job, dst, src, "", pullSecrets)
		if err != nil {
			t.Fatalf("zip remote source + remote dest should build: %v", err)
		}
		if len(plan.Argv) != 2 || plan.Argv[1][0] != "rsync" {
			t.Fatalf("argv shape = %v", plan.Argv)
		}
		joined := strings.Join(plan.Argv[1], " ")
		if !strings.Contains(joined, "u@bak.lan:/d") {
			t.Errorf("transfer should push to dest remote: %v", plan.Argv[1])
		}
		for _, line := range plan.Argv {
			for _, a := range line {
				if strings.Contains(a, "zp1") {
					t.Errorf("zip password leaked into argv: %v", line)
				}
			}
		}
	}
	{
		// zip remote source with password-auth source: SSHPASS material
		// lands in the per-step override (step 0), never in argv.
		srcPw := &config.Remote{Name: "nas", Host: "h", Port: 22, User: "u", Password: "vault:remote-nas"}
		job := config.Job{
			Name:   "x",
			Engine: "zip",
			Source: sshSrc,
			Dest:   config.Dest{Kind: "local", Path: "/out"},
			Cron:   "* * * * *",
		}
		plan, err := Build(job, nil, srcPw, "", pullSecrets)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if plan.sshPassStep[0] != "S3cr3t-PW" {
			t.Errorf("sshPassStep[0] = %q, want source password", plan.sshPassStep[0])
		}
		joined := strings.Join(plan.Argv[0], " ")
		if !strings.Contains(joined, "sshpass -e") {
			t.Errorf("password-auth pack argv should use sshpass -e: %v", plan.Argv[0])
		}
		if strings.Contains(joined, "S3cr3t-PW") {
			t.Errorf("ssh password leaked into argv: %v", plan.Argv[0])
		}
	}
	// both remote → error
	job := config.Job{
		Name:   "x", Engine: "rsync", Source: sshSrc,
		Dest: config.Dest{Kind: "ssh", Remote: "nas", Path: "/d"}, Cron: "* * * * *",
	}
	dst := &config.Remote{Name: "nas", Host: "h", Port: 22, User: "u", Key: "~/.ssh/k"}
	if _, err := Build(job, dst, src, "", pullSecrets); err == nil {
		t.Fatalf("remote source + remote dest should fail")
	}
	// missing secret lookup → vault-shaped failure surfaces as error
	badPw := &config.Remote{Name: "nas", Host: "h", Port: 22, User: "u", Password: "vault:missing"}
	job2 := config.Job{Name: "x", Engine: "rsync", Source: config.Source{Path: "/d"},
		Dest: config.Dest{Kind: "ssh", Remote: "nas", Path: "/out"}, Cron: "* * * * *"}
	if _, err := Build(job2, badPw, nil, "", pullSecrets); err == nil {
		t.Fatalf("missing password secret should fail")
	}
}
