package exec

import "testing"

func TestParseBytes(t *testing.T) {
	cases := []struct {
		engine string
		out    string
		want   int64
	}{
		{"rsync", "Total transferred file size: 1,234 bytes lorem", 1234},
		{"rsync", "some noise\nsent 100 bytes  received 20 bytes", 0},
		{"restic", "processed 2 files, 113 B in 0:00", 113},                 // restic 0.16, no dirs
		{"restic", "processed 2 files, 3 dirs, 113 B in 0:00", 113},
		{"restic", "Summary: Backed up 2 Files, 2 Dirs, 1.5 KiB in 0:01", 1536},
		{"restic", "Summary: Backed up 1 Files, 2 MiB in 0:01", 2 * 1024 * 1024},
		{"zip", "whatever", 0},
	}
	for _, c := range cases {
		if got := ParseBytes(c.engine, c.out); got != c.want {
			t.Errorf("ParseBytes(%q, %q) = %d, want %d", c.engine, c.out, got, c.want)
		}
	}
}

func TestParseSnapshot(t *testing.T) {
	out := "something\nsnapshot 56d741b6 saved\nmore"
	if got := ParseSnapshot(out); got != "56d741b6" {
		t.Errorf("ParseSnapshot = %q", got)
	}
	if got := ParseSnapshot("no snapshot here"); got != "" {
		t.Errorf("ParseSnapshot = %q, want empty", got)
	}
}
