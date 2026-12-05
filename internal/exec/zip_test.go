package exec

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	aeszip "github.com/alexmullins/zip"

	"haul/internal/config"
)

func writeTree(t *testing.T, dir string) {
	t.Helper()
	files := map[string]string{
		"a.txt":           "alpha\n",
		"sub/b.txt":       "bravo\n",
		"sub/deep/c.json": `{"x":1}`,
	}
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// aesExtraCount counts WinZip AES extra fields (0x9901) in the raw zip
// and returns the strength byte of the first one (3 = AES-256). Extra
// field layout: id(2) size(2) version(2) vendor "AE"(2) strength(1).
func aesExtraCount(t *testing.T, path string) (n int, strength byte) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+10 <= len(raw); i++ {
		if binary.LittleEndian.Uint16(raw[i:]) != 0x9901 {
			continue
		}
		size := binary.LittleEndian.Uint16(raw[i+2:])
		if size == 7 && raw[i+6] == 'A' && raw[i+7] == 'E' {
			n++
			strength = raw[i+8]
		}
	}
	return n, strength
}

func readArchive(t *testing.T, path, password string) map[string]string {
	t.Helper()
	r, err := aeszip.OpenReader(path)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer r.Close()
	out := map[string]string{}
	for _, f := range r.File {
		if password != "" {
			f.SetPassword(password)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("read entry %s: %v", f.Name, err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestPackZipAES256Roundtrip(t *testing.T) {
	src := t.TempDir()
	writeTree(t, src)
	archive := filepath.Join(t.TempDir(), "out.zip")

	size, err := packZip(src, archive, "s3cret")
	if err != nil {
		t.Fatalf("packZip: %v", err)
	}
	if size <= 0 {
		t.Fatalf("size = %d", size)
	}
	if fi, err := os.Stat(archive); err != nil || fi.Size() != size {
		t.Fatalf("archive size mismatch: %v %d != %d", err, fi.Size(), size)
	}

	// AES-256 evidence: WinZip extra field 0x9901, strength byte 3
	n, strength := aesExtraCount(t, archive)
	if n == 0 {
		t.Fatalf("no WinZip AES extra field (0x9901) found — not AES-encrypted")
	}
	if strength != 3 {
		t.Fatalf("AES strength = %d, want 3 (AES-256)", strength)
	}

	got := readArchive(t, archive, "s3cret")
	base := filepath.Base(src)
	want := map[string]string{
		base + "/a.txt":           "alpha\n",
		base + "/sub/b.txt":       "bravo\n",
		base + "/sub/deep/c.json": `{"x":1}`,
	}
	for name, content := range want {
		if got[name] != content {
			t.Errorf("entry %s = %q, want %q", name, got[name], content)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d entries, want %d", len(got), len(want))
	}

	// wrong password must not yield the plaintext (AE-2 detects it via HMAC)
	r, err := aeszip.OpenReader(archive)
	if err != nil {
		t.Fatalf("re-open: %v", err)
	}
	defer r.Close()
	f := r.File[0]
	f.SetPassword("wrong")
	rc, err := f.Open()
	if err != nil {
		// failing at open is fine too
	} else {
		b, rerr := io.ReadAll(rc)
		rc.Close()
		if rerr == nil && len(b) > 0 && string(b) == "alpha\n" {
			t.Fatalf("wrong password decrypted the entry!")
		}
	}
}

func TestPackZipPlainRoundtrip(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "one.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "plain.zip")
	if _, err := packZip(filepath.Join(src, "one.txt"), archive, ""); err != nil {
		t.Fatalf("packZip: %v", err)
	}
	if n, _ := aesExtraCount(t, archive); n != 0 {
		t.Fatalf("plain zip unexpectedly carries AES extra field")
	}
	got := readArchive(t, archive, "")
	if got["one.txt"] != "one" {
		t.Errorf("entry = %q, want %q", got["one.txt"], "one")
	}
}

// The zip engine plan must keep the documented 2-step shape:
// ["haul","zip-pack",<archive>,<source>] + rsync transfer, with the
// password resolved internally and never present in argv.
func TestZipPlanArgvShape(t *testing.T) {
	var refCalls []string
	lookup := func(name string) (string, error) {
		refCalls = append(refCalls, name)
		return "p4ssw0rd", nil
	}
	j := config.Job{
		Name:           "zipjob",
		Engine:         "zip",
		Source:         config.Source{Path: filepath.Join(t.TempDir(), "src")},
		Dest:           config.Dest{Kind: "local", Path: filepath.Join(t.TempDir(), "out")},
		ZipPasswordRef: "vault:dev-zip",
	}
	plan, err := Build(j, nil, nil, "", lookup)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(plan.Argv) != 2 {
		t.Fatalf("argv steps = %d, want 2", len(plan.Argv))
	}
	pack := plan.Argv[0]
	if pack[0] != HaulSelf || pack[1] != "zip-pack" {
		t.Fatalf("pack step = %v, want [%s zip-pack ...]", pack, HaulSelf)
	}
	if !strings.HasSuffix(pack[2], "zipjob.zip") || pack[3] != j.Source.Path {
		t.Fatalf("pack argv = %v", pack)
	}
	if plan.Argv[1][0] != "rsync" {
		t.Fatalf("transfer step = %v, want rsync", plan.Argv[1])
	}
	// the password must not appear anywhere in argv or in output argv
	for _, line := range plan.Argv {
		for _, a := range line {
			if strings.Contains(a, "p4ssw0rd") {
				t.Fatalf("password leaked into argv: %v", line)
			}
		}
	}
	for _, line := range plan.ArgvForOutput() {
		for _, a := range line {
			if strings.Contains(a, "p4ssw0rd") {
				t.Fatalf("password leaked into dry-run output")
			}
		}
	}
	if len(refCalls) != 1 || refCalls[0] != "dev-zip" {
		t.Fatalf("vault lookups = %v, want [dev-zip]", refCalls)
	}
	// plain zip job: no vault lookup at all
	plain := config.Job{Name: "zipplain", Engine: "zip",
		Source: config.Source{Path: filepath.Join(t.TempDir(), "src")},
		Dest:   config.Dest{Kind: "local", Path: filepath.Join(t.TempDir(), "out")}}
	p2, err := Build(plain, nil, nil, "", lookup)
	if err != nil {
		t.Fatalf("Build plain: %v", err)
	}
	if p2.Argv[0][1] != "zip-pack" {
		t.Fatalf("plain pack argv = %v", p2.Argv[0])
	}
}
