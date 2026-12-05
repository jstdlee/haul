package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"haul/internal/config"
	"haul/internal/daemon"
)

// tick must consume an armed skip marker, suppress the run and its history
// entry, and report the skip on stderr. No backup is executed here: the
// marker is the only thing under test.
func TestTickConsumesSkipMarkerWithoutHistory(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "haul.toml")
	toml := `version = 1
[defaults]
  state_dir = "state"
[[job]]
  name = "photos"
  engine = "rsync"
  source = "` + filepath.Join(dir, "src") + `"
  cron = "* * * * *"
  [job.dest]
    kind = "local"
    path = "` + filepath.Join(dir, "dst") + `"
`
	if err := os.WriteFile(cfgPath, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Normalize()
	lc := loadCfg{cfg: cfg, path: cfgPath}
	s := lc.state()
	if err := s.SetSkipNext("photos"); err != nil {
		t.Fatal(err)
	}

	var results []tickResult
	stderr := captureStderr(t, func() {
		results = tick(lc, daemon.Fired{}, nowRFC3339())
	})
	if len(results) != 0 {
		t.Fatalf("skipped job produced tick results: %+v", results)
	}
	if !strings.Contains(stderr, "daemon: skipped next scheduled run for photos") {
		t.Fatalf("stderr = %q, want skip line", stderr)
	}
	markers, err := s.LoadSkipNext()
	if err != nil || len(markers) != 0 {
		t.Fatalf("marker not consumed: %v, %v", markers, err)
	}
	entries, err := s.Query("photos", "", 0)
	if err != nil || len(entries) != 0 {
		t.Fatalf("skip wrote a history entry: %+v, %v", entries, err)
	}
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old }()
	fn()
	w.Close()
	b, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
