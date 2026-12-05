package exec

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	aeszip "github.com/alexmullins/zip"

	"haul/internal/config"
)

// Remote-source zip pack (M3b, D-specified mechanism: "like ssh zip then
// upload to remote"): the archive contents are streamed FROM the source
// host with `ssh … "tar -czf - -C <parent> <base>"` into a local temp
// file — the remote needs no zip tooling, only tar. The tar.gz is then
// converted locally into the job's .zip with haul's own Go zip writer
// (AES-256 when zip_password_ref is set, same writer as the local-source
// flow), and the ordinary transfer step moves it to the destination
// (local copy or ssh upload).
//
// The ssh login password (password auth) rides in the SSHPASS env var
// set by Plan.Run — never on argv.

// shQuote wraps a value in single quotes, escaping embedded single
// quotes, so it is safe as one word of the remote shell command.
func shQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// splitRemotePath splits a POSIX path into (parent, base) for
// `tar -C <parent> <base>`.
func splitRemotePath(p string) (parent, base string, err error) {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "", "", fmt.Errorf("remote source path %q has no base component", p)
	}
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i], p[i+1:], nil
	}
	return ".", p, nil
}

// tarPackArgv builds the pack-step argv: stream
// `tar -czf - -C <parent> <base>` from the remote over ssh. Password
// auth prepends sshpass -e (the password arrives via the SSHPASS env
// var at run time — never argv).
func tarPackArgv(r *config.Remote, srcPath string) ([]string, error) {
	parent, base, err := splitRemotePath(srcPath)
	if err != nil {
		return nil, err
	}
	argv := []string{"ssh", "-p", strconv.Itoa(r.Port),
		"-o", "StrictHostKeyChecking=accept-new"}
	if r.Key != "" && r.EffectiveAuth() == "key" {
		argv = append(argv, "-i", config.ExpandTilde(r.Key))
	}
	if r.EffectiveAuth() == "password" {
		argv = append([]string{"sshpass", "-e"}, argv...)
	}
	remoteCmd := fmt.Sprintf("tar -czf - -C %s %s", shQuote(parent), shQuote(base))
	return append(argv, r.User+"@"+r.Host, remoteCmd), nil
}

// tarGzToZip converts the gzipped tar at tarGzPath into a zip archive at
// zipPath, AES-256-encrypting entries when password != "" (WinZip AE-2,
// github.com/alexmullins/zip — identical to the local-source pack).
// Regular files only: directories are implicit in zip and symlinks or
// other special entries are skipped (data over metadata). Returns the
// zip size in bytes.
func tarGzToZip(tarGzPath, zipPath, password string) (int64, error) {
	in, err := os.Open(tarGzPath)
	if err != nil {
		return 0, fmt.Errorf("open tar.gz: %w", err)
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return 0, fmt.Errorf("gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	if err := os.MkdirAll(filepath.Dir(zipPath), 0o700); err != nil {
		return 0, fmt.Errorf("zip archive dir: %w", err)
	}
	out, err := os.Create(zipPath)
	if err != nil {
		return 0, fmt.Errorf("create zip: %w", err)
	}
	defer out.Close()

	w := aeszip.NewWriter(out)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("tar read: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(h.Name, "./")
		hdr := &aeszip.FileHeader{Name: name, Method: aeszip.Deflate}
		if !h.ModTime.IsZero() {
			hdr.SetModTime(h.ModTime)
		}
		if password != "" {
			hdr.SetPassword(password)
		}
		fw, err := w.CreateHeader(hdr)
		if err != nil {
			return 0, fmt.Errorf("zip create %s: %w", name, err)
		}
		if _, err := io.Copy(fw, tr); err != nil {
			return 0, fmt.Errorf("zip write %s: %w", name, err)
		}
	}
	if err := w.Close(); err != nil {
		return 0, fmt.Errorf("zip close: %w", err)
	}
	if err := out.Sync(); err != nil {
		return 0, err
	}
	size, err := out.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	return size, nil
}

// runTarPack executes the pack-step argv, streaming the remote tar.gz
// into tarPath. The ssh password (if any) rides in SSHPASS via env.
// stderr goes to logw; a failed run leaves the partial tar.gz on disk
// for post-mortem (the caller keeps the temp dir).
func runTarPack(argv []string, sshPass string, tarPath string, logw io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(tarPath), 0o700); err != nil {
		return err
	}
	tf, err := os.Create(tarPath)
	if err != nil {
		return fmt.Errorf("create temp archive: %w", err)
	}
	c := exec.Command(argv[0], argv[1:]...)
	c.Env = os.Environ()
	if sshPass != "" {
		c.Env = append(c.Env, "SSHPASS="+sshPass)
	}
	c.Stdout = tf
	c.Stderr = logw
	runErr := c.Run()
	tf.Close()
	if runErr != nil {
		return fmt.Errorf("remote tar pack: %w (partial archive at %s)", runErr, tarPath)
	}
	return nil
}
