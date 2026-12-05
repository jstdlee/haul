// Package hooks builds and delivers run-finished notifications to the
// configured channels (web / telegram / ntfy).
//
// Notify policy: fire on failure (always) and on recovery (first ok after
// ≥ 1 failure). Plain successes do NOT notify by default. The failure
// streak is persisted per job in state/notify.json and included in the
// event payload.
package hooks

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"haul/internal/config"
	"haul/internal/state"
)

// SecretFunc looks up a vault secret by name.
type SecretFunc func(name string) (string, error)

// Event is the payload posted to web hooks (and summarized for
// telegram/ntfy). Field order matches the documented shape; all keys are
// always present (empty values stay empty, no omitempty).
type Event struct {
	Event    string `json:"event"`
	Job      string `json:"job"`
	Engine   string `json:"engine"`
	Status   string `json:"status"`
	Exit     int    `json:"exit"`
	Error    string `json:"error"`
	Bytes    int64  `json:"bytes"`
	Snapshot string `json:"snapshot"`
	TS       string `json:"ts"`
	Streak   int    `json:"streak"`
}

// Event names.
const (
	EventRunFinished = "run_finished"
	EventHookTest    = "hook_test"
)

var vaultValRe = regexp.MustCompile(`vault:[A-Za-z0-9._:-]+`)

// Effective merges per-job hook config over the global one, per channel:
// a channel configured on the job replaces the global channel for that
// job; unconfigured channels fall back to global. Returns nil when no
// channel is configured at all.
func Effective(global, job *config.Hooks) *config.Hooks {
	if global == nil && job == nil {
		return nil
	}
	merged := &config.Hooks{}
	if global != nil {
		merged.Web = global.Web
		merged.Telegram = global.Telegram
		merged.Ntfy = global.Ntfy
	}
	if job != nil {
		if job.Web != nil {
			merged.Web = job.Web
		}
		if job.Telegram != nil {
			merged.Telegram = job.Telegram
		}
		if job.Ntfy != nil {
			merged.Ntfy = job.Ntfy
		}
	}
	if merged.Web == nil && merged.Telegram == nil && merged.Ntfy == nil {
		return nil
	}
	return merged
}

// ResolveRefs substitutes every "vault:<name>" token in s with the secret
// value. A missing secret fails the whole value.
func ResolveRefs(s string, lookup SecretFunc) (string, error) {
	if !strings.Contains(s, "vault:") {
		return s, nil
	}
	var out string
	last := 0
	for _, m := range vaultValRe.FindAllStringIndex(s, -1) {
		name := strings.TrimPrefix(s[m[0]:m[1]], "vault:")
		v, err := lookup(name)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", s[m[0]:m[1]], err)
		}
		out += s[last:m[0]] + v
		last = m[1]
	}
	return out + s[last:], nil
}

// Channels returns the enabled channel names of h.
func Channels(h *config.Hooks) []string {
	if h == nil {
		return nil
	}
	var out []string
	if h.Web != nil {
		out = append(out, "web")
	}
	if h.Telegram != nil {
		out = append(out, "telegram")
	}
	if h.Ntfy != nil {
		out = append(out, "ntfy")
	}
	return out
}

// Send delivers ev to every channel of h, independently. Returns a result
// map for each attempted channel: nil value = delivered, non-nil = error.
// Values never contain secret material (resolution errors quote the ref,
// not the value).
func Send(h *config.Hooks, lookup SecretFunc, ev Event) map[string]error {
	res := map[string]error{}
	if h == nil {
		return res
	}
	if h.Web != nil {
		if err := sendWeb(h.Web, lookup, ev); err != nil {
			res["web"] = err
		}
	}
	if h.Telegram != nil {
		if err := sendTelegram(h.Telegram, lookup, ev); err != nil {
			res["telegram"] = err
		}
	}
	if h.Ntfy != nil {
		if err := sendNtfy(h.Ntfy, lookup, ev); err != nil {
			res["ntfy"] = err
		}
	}
	return res
}

// AfterRun is the notify pipeline for one finished run: updates the
// streak, decides whether to notify (failure always; recovery = first ok
// after ≥ 1 failure; plain success = never), and sends. Returns the event
// that was sent (if any) and the per-channel results. state/notify.json
// in dir is updated even when no hook fires, so the streak stays true.
func AfterRun(dir string, h *config.Hooks, lookup SecretFunc, e state.Entry) (Event, map[string]error, error) {
	ns, err := state.LoadNotify(dir)
	if err != nil {
		return Event{}, nil, err
	}
	nj := ns.Entry(e.Job)
	ev := Event{
		Event:    EventRunFinished,
		Job:      e.Job,
		Engine:   e.Engine,
		Status:   e.Status,
		Exit:     e.Exit,
		Error:    e.Error,
		Bytes:    e.Bytes,
		Snapshot: e.Snapshot,
		TS:       e.TS,
	}
	notify := false
	if e.Status == "failed" {
		nj.Streak++
		nj.LastStatus = "failed"
		ev.Streak = nj.Streak
		notify = true
	} else {
		prior := nj.Streak
		ev.Streak = prior
		nj.Streak = 0
		nj.LastStatus = "ok"
		if prior >= 1 {
			notify = true // recovery
		}
	}
	var sent map[string]error
	if notify {
		sent = Send(h, lookup, ev)
		for _, r := range sent {
			if r == nil {
				nj.MarkNotified()
			}
		}
	}
	if err := ns.Save(dir); err != nil {
		return ev, sent, err
	}
	return ev, sent, nil
}

// TestEvent is the synthetic event for `haul hook test`.
func TestEvent() Event {
	return Event{
		Event:  EventHookTest,
		Job:    "haul-hook-test",
		Status: "ok",
		TS:     time.Now().UTC().Format(time.RFC3339),
	}
}

// sendWeb POSTs the event JSON to the configured url with custom headers
// (vault refs resolved). 10s timeout, 1 retry.
func sendWeb(w *config.HookWeb, lookup SecretFunc, ev Event) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	headers := map[string]string{"Content-Type": "application/json"}
	for k, v := range w.Headers {
		rv, err := ResolveRefs(v, lookup)
		if err != nil {
			return fmt.Errorf("header %q: %w", k, err)
		}
		headers[k] = rv
	}
	return post(w.URL, headers, body)
}

// sendTelegram POSTs a one-line summary to the bot API. The bot token
// comes from the vault (token_ref); it is part of the URL path only.
func sendTelegram(t *config.HookTelegram, lookup SecretFunc, ev Event) error {
	token, err := lookup(strings.TrimPrefix(t.TokenRef, "vault:"))
	if err != nil {
		return fmt.Errorf("token_ref: %w", err)
	}
	payload, err := json.Marshal(map[string]string{
		"chat_id": t.ChatID,
		"text":    Summary(ev),
	})
	if err != nil {
		return err
	}
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)
	headers := map[string]string{"Content-Type": "application/json"}
	return post(url, headers, payload)
}

// sendNtfy POSTs the summary to the topic url with Title and
// Authorization headers. auth_ref resolves to either a verbatim header
// value ("Bearer x" / "Basic x") or bare "user:pass" credentials, which
// are base64-encoded into a Basic header.
func sendNtfy(n *config.HookNtfy, lookup SecretFunc, ev Event) error {
	headers := map[string]string{
		"Title":       Title(ev),
		"Content-Type": "text/plain; charset=utf-8",
	}
	if n.AuthRef != "" {
		v, err := lookup(strings.TrimPrefix(n.AuthRef, "vault:"))
		if err != nil {
			return fmt.Errorf("auth_ref: %w", err)
		}
		switch {
		case strings.Contains(v, " "):
			headers["Authorization"] = v // verbatim: "Bearer x" / "Basic x"
		case v != "":
			headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(v))
		}
	}
	return post(n.URL, headers, []byte(Summary(ev)))
}

// post sends one HTTP request with a 10s timeout and 1 retry (i.e. at
// most 2 attempts) on transport error or HTTP 5xx. Returns nil on 2xx.
func post(url string, headers map[string]string, body []byte) error {
	client := &http.Client{Timeout: 10 * time.Second}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Second)
		}
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		if resp.StatusCode >= 300 {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil
	}
	return lastErr
}

// Title is the short headline (ntfy Title header).
func Title(ev Event) string {
	if ev.Status == "ok" {
		return fmt.Sprintf("haul: %s OK", ev.Job)
	}
	return fmt.Sprintf("haul: %s FAILED", ev.Job)
}

// Summary is the one-line human text for telegram/ntfy.
func Summary(ev Event) string {
	if ev.Status == "ok" {
		if ev.Streak >= 1 {
			return fmt.Sprintf("haul: %s (%s) RECOVERED — ok after %d failure(s), exit %d",
				ev.Job, ev.Engine, ev.Streak, ev.Exit)
		}
		return fmt.Sprintf("haul: %s (%s) ok, exit %d", ev.Job, ev.Engine, ev.Exit)
	}
	msg := ev.Error
	if msg == "" {
		msg = fmt.Sprintf("exit %d", ev.Exit)
	}
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return fmt.Sprintf("haul: %s (%s) FAILED, exit %d, streak %d: %s",
		ev.Job, ev.Engine, ev.Exit, ev.Streak, msg)
}
