package hooks

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"haul/internal/config"
	"haul/internal/state"
)

func lookupOK(name string) (string, error) {
	switch name {
	case "webhook-header":
		return "Bearer hvault-token", nil
	case "tg":
		return "T0K3N", nil
	case "ntfy":
		return "user:pass", nil
	case "ntfy-bearer":
		return "Bearer tkn", nil
	}
	return "", fmt.Errorf("secret %q not found", name)
}

func lookupFail(name string) (string, error) { return "", fmt.Errorf("secret %q not found", name) }

func okEntry(job string, ok bool) state.Entry {
	e := state.Entry{TS: time.Now().UTC().Format(time.RFC3339), Job: job,
		Engine: "zip", Exit: 0, Status: "ok"}
	if !ok {
		e.Status = "failed"
		e.Exit = 1
		e.Error = "rsync exploded"
	}
	return e
}

// --- Effective merge ---------------------------------------------------------

func TestEffectiveMerge(t *testing.T) {
	g := &config.Hooks{Web: &config.HookWeb{URL: "http://global"}, Ntfy: &config.HookNtfy{URL: "http://ntfy"}}
	j := &config.Hooks{Web: &config.HookWeb{URL: "http://job"}}
	m := Effective(g, j)
	if m.Web.URL != "http://job" || m.Ntfy.URL != "http://ntfy" {
		t.Fatalf("merge = %+v", m)
	}
	if m := Effective(nil, nil); m != nil {
		t.Fatalf("Effective(nil,nil) = %+v", m)
	}
	// only per-job hooks configured
	if m := Effective(nil, &config.Hooks{Web: &config.HookWeb{URL: "u"}}); m == nil || m.Web.URL != "u" {
		t.Fatalf("Effective(nil, job) = %+v", m)
	}
}

// --- ResolveRefs --------------------------------------------------------------

func TestResolveRefs(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"plain", "plain", false},
		{"vault:webhook-header", "Bearer hvault-token", false},
		{"Bearer vault:webhook-header", "Bearer Bearer hvault-token", false},
		{"vault:missing", "", true},
	}
	for _, c := range cases {
		got, err := ResolveRefs(c.in, lookupOK)
		if c.wantErr {
			if err == nil {
				t.Errorf("ResolveRefs(%q): want error", c.in)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("ResolveRefs(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
}

// --- Web hook payload + headers + retry ---------------------------------------

func TestSendWebPayloadAndHeaders(t *testing.T) {
	var got http.Header
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		buf, _ := io.ReadAll(r.Body)
		body = buf
		w.WriteHeader(200)
	}))
	defer srv.Close()

	h := &config.Hooks{Web: &config.HookWeb{
		URL:     srv.URL + "/hook",
		Headers: map[string]string{"Authorization": "vault:webhook-header", "X-Static": "always"},
	}}
	ev := Event{Event: EventRunFinished, Job: "zip-local", Engine: "zip", Status: "failed",
		Exit: 1, Error: "boom", TS: "2026-12-05T10:00:00Z", Streak: 2}
	if err := sendWeb(h.Web, lookupOK, ev); err != nil {
		t.Fatalf("sendWeb: %v", err)
	}
	if got.Get("Authorization") != "Bearer hvault-token" {
		t.Errorf("Authorization = %q", got.Get("Authorization"))
	}
	if got.Get("X-Static") != "always" {
		t.Errorf("X-Static = %q", got.Get("X-Static"))
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("payload not json: %v (%q)", err, body)
	}
	for _, k := range []string{"event", "job", "engine", "status", "exit", "error", "bytes", "snapshot", "ts", "streak"} {
		if _, ok := payload[k]; !ok {
			t.Errorf("payload missing key %q: %v", k, payload)
		}
	}
	if payload["event"] != EventRunFinished || payload["status"] != "failed" ||
		payload["streak"] != float64(2) || payload["job"] != "zip-local" {
		t.Errorf("payload = %v", payload)
	}
}

func TestSendWebRetriesOnce(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	h := &config.HookWeb{URL: srv.URL}
	if err := sendWeb(h, lookupOK, Event{Event: EventHookTest, Job: "x", TS: "t"}); err != nil {
		t.Fatalf("expected success on retry, got %v", err)
	}
	if attempts.Load() != 2 {
		t.Errorf("attempts = %d, want 2", attempts.Load())
	}
}

func TestSendWebHardFail(t *testing.T) {
	// 4xx: no retry, fails after one attempt
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(404)
	}))
	defer srv.Close()
	err := sendWeb(&config.HookWeb{URL: srv.URL}, lookupOK, Event{Event: EventHookTest, Job: "x", TS: "t"})
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("want 404 error, got %v", err)
	}
	if attempts.Load() != 1 {
		t.Errorf("4xx attempts = %d, want 1 (no retry)", attempts.Load())
	}
	// unresolved vault ref fails the whole send without any HTTP traffic
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not be reached")
	}))
	defer srv2.Close()
	err = sendWeb(&config.HookWeb{URL: srv2.URL,
		Headers: map[string]string{"Authorization": "vault:nope"}}, lookupOK,
		Event{Event: EventHookTest, Job: "x", TS: "t"})
	if err == nil || !strings.Contains(err.Error(), "vault:nope") {
		t.Fatalf("want vault error, got %v", err)
	}
}

// --- Telegram + ntfy payload construction (transport interception) ------------

type captureTransport struct {
	reqs   []*http.Request
	bodies []string
	srv    *httptest.Server
	base   http.RoundTripper // original transport (captured before swap)
}

func (c *captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.String(), "api.telegram.org") {
		// redirect the real API host to the local test server
		u := r.URL
		u.Scheme = "http"
		u.Host = strings.TrimPrefix(c.srv.URL, "http://")
		r.URL = u
	}
	body := make([]byte, 0)
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		body = b
		// forward a fresh body for the real transport
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	c.reqs = append(c.reqs, r.Clone(context.Background()))
	c.bodies = append(c.bodies, string(body))
	return c.base.RoundTrip(r)
}

func TestSendTelegramPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer srv.Close()
	old := http.DefaultTransport
	tr := &captureTransport{srv: srv, base: old}
	http.DefaultTransport = tr
	defer func() { http.DefaultTransport = old }()

	tg := &config.HookTelegram{ChatID: "-100123", TokenRef: "vault:tg"}
	err := sendTelegram(tg, lookupOK, Event{Event: EventRunFinished, Job: "j", Engine: "rsync",
		Status: "failed", Exit: 1, TS: "t", Streak: 1})
	if err != nil {
		t.Fatalf("sendTelegram: %v", err)
	}
	if len(tr.reqs) != 1 {
		t.Fatalf("requests = %d", len(tr.reqs))
	}
	if !strings.Contains(tr.reqs[0].URL.Path, "/botT0K3N/sendMessage") {
		t.Errorf("url path = %q, want bot token embedded", tr.reqs[0].URL.Path)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(tr.bodies[0]), &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload["chat_id"] != "-100123" {
		t.Errorf("chat_id = %v", payload["chat_id"])
	}
	if txt, _ := payload["text"].(string); !strings.Contains(txt, "FAILED") || !strings.Contains(txt, "streak 1") {
		t.Errorf("text = %q", txt)
	}
	// missing secret must fail
	if err := sendTelegram(tg, lookupFail, Event{Event: EventHookTest, Job: "x", TS: "t"}); err == nil {
		t.Errorf("want token lookup error")
	}
}

func TestSendNtfyForms(t *testing.T) {
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"), r.Header.Get("Title"))
		w.WriteHeader(200)
	}))
	defer srv.Close()

	// basic credentials form: "user:pass" → base64 Basic
	if err := sendNtfy(&config.HookNtfy{URL: srv.URL, AuthRef: "vault:ntfy"}, lookupOK,
		Event{Event: EventHookTest, Job: "j", TS: "t"}); err != nil {
		t.Fatalf("basic form: %v", err)
	}
	// verbatim bearer form
	if err := sendNtfy(&config.HookNtfy{URL: srv.URL, AuthRef: "vault:ntfy-bearer"}, lookupOK,
		Event{Event: EventHookTest, Job: "j", TS: "t"}); err != nil {
		t.Fatalf("bearer form: %v", err)
	}
	if len(auths) != 4 {
		t.Fatalf("captured headers = %v", auths)
	}
	wantBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:pass"))
	if auths[0] != wantBasic {
		t.Errorf("basic auth = %q, want %q", auths[0], wantBasic)
	}
	if auths[2] != "Bearer tkn" {
		t.Errorf("bearer auth = %q", auths[2])
	}
	if auths[1] != "haul: j FAILED" {
		t.Errorf("Title = %q", auths[1])
	}
}

// --- Streak / notify pipeline --------------------------------------------------

func TestAfterRunStreakAndRecovery(t *testing.T) {
	dir := t.TempDir()
	h := &config.Hooks{Web: &config.HookWeb{URL: "http://127.0.0.1:1/never"}}

	// success first: no notify by default
	ev, sent, err := AfterRun(dir, h, lookupOK, okEntry("jobA", true))
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 || ev.Streak != 0 {
		t.Errorf("plain success notified: sent=%v ev=%+v", sent, ev)
	}
	if got := nsStreak(dir, "jobA"); got != 0 {
		t.Errorf("streak = %d, want 0", got)
	}

	// two failures: notify each, streak grows
	for want := 1; want <= 2; want++ {
		ev, sent, err = AfterRun(dir, h, lookupOK, okEntry("jobA", false))
		if err != nil {
			t.Fatal(err)
		}
	if _, ok := sent["web"]; !ok {
			t.Errorf("failure did not notify web (want=%d)", want)
		}
		if ev.Streak != want {
			t.Errorf("streak = %d, want %d", ev.Streak, want)
		}
	}
	if got := nsStreak(dir, "jobA"); got != 2 {
		t.Errorf("persisted streak = %d, want 2", got)
	}

	// recovery: first ok after ≥1 failure → notify with prior streak, then reset
	ev, sent, err = AfterRun(dir, h, lookupOK, okEntry("jobA", true))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sent["web"]; !ok {
		t.Errorf("recovery did not notify")
	}
	if ev.Streak != 2 {
		t.Errorf("recovery ev.Streak = %d, want 2", ev.Streak)
	}
	if got := nsStreak(dir, "jobA"); got != 0 {
		t.Errorf("streak after recovery = %d, want 0", got)
	}

	// success again: silent
	if _, sent, _ = AfterRun(dir, h, lookupOK, okEntry("jobA", true)); len(sent) != 0 {
		t.Errorf("second success notified")
	}

	// no hooks configured: streak still tracked, nothing sent
	h2 := &config.Hooks{}
	if _, sent, err = AfterRun(dir, h2, lookupOK, okEntry("jobB", false)); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 {
		t.Errorf("empty hooks sent something: %v", sent)
	}
	if got := nsStreak(dir, "jobB"); got != 1 {
		t.Errorf("streak without hooks = %d, want 1", got)
	}
}

func nsStreak(dir, job string) int {
	ns, err := state.LoadNotify(dir)
	if err != nil {
		return -1
	}
	return ns.Streak(job)
}

func TestSummaryText(t *testing.T) {
	f := Event{Event: EventRunFinished, Job: "z", Engine: "restic", Status: "failed", Exit: 2, Streak: 3, Error: "boom"}
	s := Summary(f)
	if !strings.Contains(s, `z`) || !strings.Contains(s, "FAILED") || !strings.Contains(s, "streak 3") || !strings.Contains(s, "boom") {
		t.Errorf("Summary(failed) = %q", s)
	}
	rec := Event{Job: "z", Engine: "zip", Status: "ok", Exit: 0, Streak: 2}
	if s := Summary(rec); !strings.Contains(s, "RECOVERED") || !strings.Contains(s, "2 failure") {
		t.Errorf("Summary(recovery) = %q", s)
	}
	plain := Event{Job: "z", Status: "ok", Exit: 0, Streak: 0}
	if s := Summary(plain); !strings.Contains(s, "ok") || strings.Contains(s, "RECOVERED") {
		t.Errorf("Summary(plain ok) = %q", s)
	}
	if Title(f) != "haul: z FAILED" {
		t.Errorf("Title = %q", Title(f))
	}
}
