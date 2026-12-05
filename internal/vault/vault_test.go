package vault

import (
	"os"
	"strings"
	"testing"
)

func TestRoundtrip(t *testing.T) {
	t.Setenv("HAUL_VAULT_PASS", "test-passphrase")
	p := t.TempDir() + "/vault.enc"

	in := map[string]string{"alpha": "value-for-alpha", "beta": "value-for-beta"}
	if err := Save(p, in); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// the file must be age-encrypted: no plaintext inside
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "value-for") {
		t.Fatal("vault file contains plaintext!")
	}
	if !strings.Contains(string(data), "age-encryption.org/v1") {
		t.Fatalf("vault file is not an age file: %q", string(data[:min(80, len(data))]))
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("vault perms = %v, want 0600", fi.Mode().Perm())
	}

	m, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(m) != 2 || m["alpha"] != "value-for-alpha" || m["beta"] != "value-for-beta" {
		t.Errorf("roundtrip mismatch: %v", m)
	}

	if got := Names(m); len(got) != 2 || got[0] != "alpha" {
		t.Errorf("Names = %v", got)
	}
}

func TestWrongPassphrase(t *testing.T) {
	t.Setenv("HAUL_VAULT_PASS", "right-pass")
	p := t.TempDir() + "/vault.enc"
	if err := Save(p, map[string]string{"s": "v"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HAUL_VAULT_PASS", "wrong-pass")
	_, err := Load(p)
	ue, ok := err.(*UnavailableError)
	if !ok {
		t.Fatalf("want UnavailableError, got %v", err)
	}
	if !strings.Contains(ue.Msg, "wrong passphrase") {
		t.Errorf("msg: %s", ue.Msg)
	}
}

func TestMissingPassphrase(t *testing.T) {
	t.Setenv("HAUL_VAULT_PASS", "")
	_, err := Load(t.TempDir() + "/vault.enc")
	if _, ok := err.(*UnavailableError); !ok {
		t.Fatalf("want UnavailableError for missing HAUL_VAULT_PASS, got %v", err)
	}
}

func TestMissingFile(t *testing.T) {
	t.Setenv("HAUL_VAULT_PASS", "x")
	m, err := Load(t.TempDir() + "/nonexistent.enc")
	if err != nil || len(m) != 0 {
		t.Fatalf("missing vault should load empty, got %v %v", m, err)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
