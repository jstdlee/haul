package main

import (
	"encoding/json"
	"testing"

	"haul/internal/config"
	"haul/internal/state"
)

func TestViewOfIncludesSkipNext(t *testing.T) {
	cache := &statusCache{
		m:    map[string]state.Entry{},
		skip: map[string]string{"photos": "2026-12-05T20:00:00Z"},
	}
	v := viewOf(config.Job{Name: "photos", Engine: "restic", Cron: "* * * * *"}, cache)
	if !v.SkipNext {
		t.Fatal("viewOf should report the armed marker")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `"skip_next":true`
	if !contains(raw, want) {
		t.Fatalf("job view JSON = %s, want %s", raw, want)
	}
	unarmed := viewOf(config.Job{Name: "notes", Engine: "rsync", Cron: "* * * * *"}, cache)
	if unarmed.SkipNext {
		t.Fatal("job without a marker must report skip_next=false")
	}
}

func TestSkipNextViewJSONShape(t *testing.T) {
	raw, err := json.Marshal(skipNextView{Job: "photos", SkipNext: true, SetAt: "2026-12-05T20:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"job":"photos","skip_next":true,"set_at":"2026-12-05T20:00:00Z"}`
	if string(raw) != want {
		t.Fatalf("skip-next JSON = %s, want %s", raw, want)
	}
}

func contains(b []byte, s string) bool {
	for i := 0; i+len(s) <= len(b); i++ {
		if string(b[i:i+len(s)]) == s {
			return true
		}
	}
	return false
}
