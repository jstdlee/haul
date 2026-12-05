package exec

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	aeszip "github.com/alexmullins/zip"
)

// packZip writes <source> (a file or a directory, recursive) into the zip
// archive at <archive>, using haul's own Go zip writer — no Info-ZIP binary.
// When password != "" entries are encrypted with WinZip AE-2 / AES-256
// (github.com/alexmullins/zip); an empty password produces an ordinary
// deflate zip. Returns the archive size in bytes.
//
// This replaces the M1 `zip -P` step: the M1 deviation (legacy ZipCrypto)
// is fixed as of M2. The password never reaches any argv.
func packZip(source, archive, password string) (int64, error) {
	// collect files: (name inside archive, absolute path)
	type item struct{ name, path string }
	var items []item
	fi, err := os.Stat(source)
	if err != nil {
		return 0, fmt.Errorf("zip source: %w", err)
	}
	if fi.IsDir() {
		base := filepath.Base(source)
		err = filepath.Walk(source, func(p string, info os.FileInfo, werr error) error {
			if werr != nil {
				return werr
			}
			if info.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(source, p)
			if err != nil {
				return err
			}
			items = append(items, item{name: base + "/" + filepath.ToSlash(rel), path: p})
			return nil
		})
		if err != nil {
			return 0, fmt.Errorf("zip walk: %w", err)
		}
	} else {
		items = append(items, item{name: filepath.Base(source), path: source})
	}

	if err := os.MkdirAll(filepath.Dir(archive), 0o700); err != nil {
		return 0, fmt.Errorf("zip archive dir: %w", err)
	}
	out, err := os.Create(archive)
	if err != nil {
		return 0, fmt.Errorf("create archive: %w", err)
	}
	defer out.Close()

	w := aeszip.NewWriter(out)
	for _, it := range items {
		h := &aeszip.FileHeader{Name: it.name, Method: aeszip.Deflate}
		if info, err := os.Stat(it.path); err == nil {
			h.SetModTime(info.ModTime())
		}
		if password != "" {
			// AES-256 entry encryption (WinZip AE-2, strength 3); the
			// password must be set on the header before CreateHeader.
			h.SetPassword(password)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			return 0, fmt.Errorf("zip create %s: %w", it.name, err)
		}
		in, err := os.Open(it.path)
		if err != nil {
			return 0, fmt.Errorf("zip open %s: %w", it.path, err)
		}
		_, err = io.Copy(f, in)
		in.Close()
		if err != nil {
			return 0, fmt.Errorf("zip write %s: %w", it.name, err)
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
