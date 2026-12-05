// Package vault implements the encrypted secrets store: a single
// age-symmetric-encrypted file (vault.enc, 0600) holding name → value,
// unlocked with the passphrase from $HAUL_VAULT_PASS.
package vault

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"filippo.io/age"
)

// ErrUnavailable signals the vault cannot be opened (exit code 4):
// missing passphrase env, missing file, or wrong passphrase.
type UnavailableError struct{ Msg string }

func (e *UnavailableError) Error() string { return e.Msg }

func unavailable(format string, args ...any) error {
	return &UnavailableError{Msg: fmt.Sprintf(format, args...)}
}

// Load reads and decrypts the vault at path, returning the name→value map.
func Load(path string) (map[string]string, error) {
	pass, err := Passphrase()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, unavailable("read vault: %v", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]string{}, nil
	}
	identity, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, unavailable("vault identity: %v", err)
	}
	r, err := age.Decrypt(bytes.NewReader(data), identity)
	if err != nil {
		return nil, unavailable("decrypt vault %s (wrong passphrase in HAUL_VAULT_PASS?): %v", path, err)
	}
	dec, err := io.ReadAll(r)
	if err != nil {
		return nil, unavailable("decrypt vault: %v", err)
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(dec), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		name, val, ok := strings.Cut(line, "\t")
		if !ok {
			continue // skip malformed
		}
		m[name] = val
	}
	return m, nil
}

// Save encrypts and writes the name→value map to path (age, 0600).
func Save(path string, m map[string]string) error {
	pass, err := Passphrase()
	if err != nil {
		return err
	}
	recipient, err := age.NewScryptRecipient(pass)
	if err != nil {
		return fmt.Errorf("vault recipient: %w", err)
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	var plain bytes.Buffer
	for _, n := range names {
		fmt.Fprintf(&plain, "%s\t%s\n", n, m[n])
	}
	var enc bytes.Buffer
	w, err := age.Encrypt(&enc, recipient) // writes ciphertext into enc
	if err != nil {
		return err
	}
	if _, err := w.Write(plain.Bytes()); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(dirOf(path), 0o700); err != nil {
		return err
	}
	// atomic-ish write via temp file
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, enc.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return "."
}

// Passphrase reads HAUL_VAULT_PASS.
func Passphrase() (string, error) {
	p := os.Getenv("HAUL_VAULT_PASS")
	if p == "" {
		return "", unavailable("vault unavailable: HAUL_VAULT_PASS is not set")
	}
	return p, nil
}

// Names returns sorted secret names.
func Names(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
