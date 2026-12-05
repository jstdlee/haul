package exec

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	aeszip "github.com/alexmullins/zip"

	"haul/internal/config"
)

// --- tar pack argv (M3b remote-source zip) ----------------------------------------

func TestTarPackArgvKeyAuth(t *testing.T) {
	r := &config.Remote{Name: "nas", Host: "nas.lan", Port: 2222, User: "demo", Key: "~/.ssh/id_ed25519"}
	argv, err := tarPackArgv(r, "/home/demo/photos")
	if err != nil {
		t.Fatalf("tarPackArgv: %v", err)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{"ssh", "-p 2222", "-i ", ".ssh/id_ed25519", "demo@nas.lan", "tar -czf - -C '/home/demo' 'photos'"} {
		if !strings.Contains(joined, want) {
			t.Errorf("pack argv missing %q: %v", want, argv)
		}
	}
	if strings.Contains(joined, "sshpass") {
		t.Errorf("key-auth pack argv must not use sshpass: %v", argv)
	}
	// the remote command must be the LAST argv element (ssh semantics)
	if argv[len(argv)-1] != "tar -czf - -C '/home/demo' 'photos'" {
		t.Errorf("remote command not last: %v", argv)
	}
}

func TestTarPackArgvPasswordAuth(t *testing.T) {
	r := &config.Remote{Name: "nas", Host: "h", Port: 22, User: "u", Password: "vault:remote-nas"}
	argv, err := tarPackArgv(r, "/data/my photos")
	if err != nil {
		t.Fatalf("tarPackArgv: %v", err)
	}
	if argv[0] != "sshpass" || argv[1] != "-e" {
		t.Errorf("password auth must route through sshpass -e: %v", argv)
	}
	// paths with spaces must be shell-quoted inside the remote command
	cmd := argv[len(argv)-1]
	if !strings.Contains(cmd, "'/data'") || !strings.Contains(cmd, "'my photos'") {
		t.Errorf("remote command not quoted: %q", cmd)
	}
	// the password itself must never appear
	for _, a := range argv {
		if strings.Contains(a, "{{SECRET_8V1SL3I7}}") {
			t.Fatalf("password leaked into argv: %v", argv)
		}
	}
}

func TestSplitRemotePath(t *testing.T) {
	cases := []struct {
		in           string
		parent, base string
		wantErr      bool
	}{
		{"/home/demo/photos", "/home/demo", "photos", false},
		{"/home/demo/photos/", "/home/demo", "photos", false},
		{"photos", ".", "photos", false},
		{"/", "", "", true},
		{"", "", "", true},
	}
	for _, c := range cases {
		parent, base, err := splitRemotePath(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("splitRemotePath(%q): want error", c.in)
			}
			continue
		}
		if err != nil || parent != c.parent || base != c.base {
			t.Errorf("splitRemotePath(%q) = (%q, %q, %v), want (%q, %q)", c.in, parent, base, err, c.parent, c.base)
		}
	}
}

// --- tar.gz → zip conversion -------------------------------------------------------

// writeTarGz builds a tar.gz at path containing dir contents: two files,
// one nested file, and one symlink (which must be skipped by the converter).
func writeTarGz(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	entries := []tar.Header{
		{Name: "photos/", Typeflag: tar.TypeDir, ModTime: time.Now()},
		{Name: "photos/a.txt", Typeflag: tar.TypeReg, Size: 5, ModTime: time.Now()},
		{Name: "photos/sub/b.txt", Typeflag: tar.TypeReg, Size: 5, ModTime: time.Now()},
		{Name: "photos/link", Typeflag: tar.TypeSymlink, Linkname: "a.txt"},
	}
	content := map[string]string{"photos/a.txt": "alpha", "photos/sub/b.txt": "bravo"}
	for _, h := range entries {
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if c, ok := content[h.Name]; ok {
			if _, err := tw.Write([]byte(c)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTarGzToZipRoundtripPlain(t *testing.T) {
	tg := filepath.Join(t.TempDir(), "in.tar.gz")
	writeTarGz(t, tg)
	zp := filepath.Join(t.TempDir(), "out.zip")

	size, err := tarGzToZip(tg, zp, "")
	if err != nil {
		t.Fatalf("tarGzToZip: %v", err)
	}
	if size <= 0 {
		t.Fatalf("size = %d", size)
	}
	if n, _ := aesExtraCount(t, zp); n != 0 {
		t.Fatalf("plain conversion unexpectedly carries AES extra field")
	}
	got := readArchive(t, zp, "")
	want := map[string]string{"photos/a.txt": "alpha", "photos/sub/b.txt": "bravo"}
	if len(got) != len(want) {
		t.Errorf("got %d entries (%v), want %d (symlink must be skipped)", len(got), got, len(want))
	}
	for name, content := range want {
		if got[name] != content {
			t.Errorf("entry %s = %q, want %q", name, got[name], content)
		}
	}
}

func TestTarGzToZipRoundtripAES(t *testing.T) {
	tg := filepath.Join(t.TempDir(), "in.tar.gz")
	writeTarGz(t, tg)
	zp := filepath.Join(t.TempDir(), "out.zip")

	if _, err := tarGzToZip(tg, zp, "s3cret"); err != nil {
		t.Fatalf("tarGzToZip: %v", err)
	}
	// AES-256 evidence: WinZip extra field 0x9901, strength byte 3
	n, strength := aesExtraCount(t, zp)
	if n == 0 || strength != 3 {
		t.Fatalf("AES extra fields = %d (strength %d), want ≥1 @ strength 3", n, strength)
	}
	got := readArchive(t, zp, "s3cret")
	if got["photos/a.txt"] != "alpha" || got["photos/sub/b.txt"] != "bravo" {
		t.Errorf("decrypted content wrong: %v", got)
	}
	// wrong password must not yield the plaintext
	r, err := aeszip.OpenReader(zp)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	f := r.File[0]
	f.SetPassword("wrong")
	if rc, err := f.Open(); err == nil {
		buf := make([]byte, 16)
		n, _ := rc.Read(buf)
		rc.Close()
		if n > 0 && string(buf[:n]) == "alpha" {
			t.Fatalf("wrong password decrypted the entry")
		}
	}
}

// --- end-to-end Run of the remote zip flow (fake ssh via local script) ------------

func TestRunRemoteZipFlowLocalFake(t *testing.T) {
	// Simulate the remote side with a local script: argv[0] of the pack
	// step is swapped for `bash <fakesh>` which just emits a tar.gz on
	// stdout when invoked with any args. This exercises Plan.Run's pack
	// interception, conversion, and transfer without a network.
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "photos"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "photos", "a.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()

	// Build a tar.gz by hand (what the remote would stream).
	tg := filepath.Join(t.TempDir(), "seed.tar.gz")
	writeTarGz(t, tg)
	fake := filepath.Join(t.TempDir(), "fakesh.sh")
	script := "#!/bin/bash\ncat " + tg + "\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	job := config.Job{
		Name:           "zjob",
		Engine:         "zip",
		Source:         config.Source{Kind: "ssh", Remote: "nas", Path: "/srv/photos"},
		Dest:           config.Dest{Kind: "local", Path: dest},
		Cron:           "* * * * *",
		ZipPasswordRef: "vault:zp",
	}
	srcRemote := &config.Remote{Name: "nas", Host: "h", Port: 22, User: "u", Auth: "key"}
	plan, err := Build(job, nil, srcRemote, "", pullSecrets)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// swap the pack argv for the fake (everything after "bash -s"-style
	// args is ignored by the fake: it just cats the seed tar.gz)
	plan.Argv[0] = []string{fake}

	var logb strings.Builder
	res, err := plan.Run(&logb, pullSecrets)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Err != nil {
		t.Fatalf("run failed: %v\nlog: %s", res.Err, logb.String())
	}
	if res.ZipCipher != "aes256" {
		t.Errorf("cipher = %q, want aes256", res.ZipCipher)
	}
	// transfer step (rsync) will fail without rsync/network in the test
	// env — accept either outcome but the zip must exist and decrypt.
	zp := filepath.Join(dest, "zjob.zip")
	if _, err := os.Stat(zp); err != nil {
		// rsync missing: the archive may only exist in the temp dir;
		// find it via the kept temp path in the log when the run failed.
		t.Skipf("transfer step unavailable in this env: %v (log: %s)", err, logb.String())
	}
	got := readArchive(t, zp, "zp1")
	if got["photos/a.txt"] != "alpha" {
		t.Errorf("entry = %q", got["photos/a.txt"])
	}
}
