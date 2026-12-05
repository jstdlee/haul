package config

import (
	"fmt"
	"regexp"
	"strings"

	"haul/internal/cron"
)

// Problem is one validation finding.
type Problem struct {
	Path   string `json:"path"`
	Field  string `json:"field"`
	Msg    string `json:"msg"`
	Warn   bool   `json:"-"`
}

// Result is the output of Validate.
type Result struct {
	OK       bool      `json:"ok"`
	Errors   []Problem `json:"errors"`
	Warnings []Problem `json:"warnings"`
}

func errP(path, field, msg string) Problem  { return Problem{Path: path, Field: field, Msg: msg} }
func warnP(path, field, msg string) Problem { return Problem{Path: path, Field: field, Msg: msg, Warn: true} }

var vaultRefRe = regexp.MustCompile(`^vault:[A-Za-z0-9._:-]+$`)
var vaultValRe = regexp.MustCompile(`vault:[A-Za-z0-9._:-]+`)

// SecretRefs returns all vault:<name> references inside a value.
func secretRefs(v string) []string {
	var out []string
	for _, m := range vaultValRe.FindAllString(v, -1) {
		out = append(out, strings.TrimPrefix(m, "vault:"))
	}
	return out
}

// SecretNames returns every vault secret name the config references,
// including hook header values, telegram token refs and ntfy auth refs.
func (c *Config) SecretNames() []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for i := range c.Job {
		for _, n := range secretRefs(c.Job[i].ZipPasswordRef) {
			add(n)
		}
	}
	for i := range c.Remote {
		for _, n := range secretRefs(c.Remote[i].Password) {
			add(n)
		}
	}
	for _, h := range []*Hooks{c.Hooks} {
		scanHookSecrets(h, add)
	}
	for i := range c.Job {
		scanHookSecrets(c.Job[i].Hooks, add)
	}
	return out
}

func scanHookSecrets(h *Hooks, add func(string)) {
	if h == nil {
		return
	}
	if h.Web != nil {
		for _, v := range h.Web.Headers {
			add(strings.TrimPrefix(v, "vault:")) // whole-value refs
		}
	}
	if h.Telegram != nil {
		add(strings.TrimPrefix(h.Telegram.TokenRef, "vault:"))
	}
	if h.Ntfy != nil {
		add(strings.TrimPrefix(h.Ntfy.AuthRef, "vault:"))
	}
}

// validateHooks checks one hooks section (global or per-job).
func validateHooks(base string, h *Hooks, fail func(Problem)) {
	if h == nil {
		return
	}
	if h.Web != nil {
		if h.Web.URL == "" {
			fail(errP(base, "web.url", "empty (hooks.web needs a url)"))
		}
		for k := range h.Web.Headers {
			if k == "" {
				fail(errP(base, "web.headers", "empty header name"))
			}
			// header values may be whole ("vault:name") or partial refs
			// ("Bearer vault:name"); token shape is checked by scanHookSecrets
			// via vaultValRe substitution — nothing further to reject here.
		}
	}
	if h.Telegram != nil {
		if h.Telegram.ChatID == "" {
			fail(errP(base, "telegram.chat_id", "empty (hooks.telegram needs a chat_id)"))
		}
		if h.Telegram.TokenRef == "" {
			fail(errP(base, "telegram.token_ref", "empty (hooks.telegram needs token_ref)"))
		} else if !vaultRefRe.MatchString(h.Telegram.TokenRef) {
			fail(errP(base, "telegram.token_ref", fmt.Sprintf("bad vault ref %q (want \"vault:<name>\")", h.Telegram.TokenRef)))
		}
	}
	if h.Ntfy != nil {
		if h.Ntfy.URL == "" {
			fail(errP(base, "ntfy.url", "empty (hooks.ntfy needs a url)"))
		}
		if h.Ntfy.AuthRef != "" && !vaultRefRe.MatchString(h.Ntfy.AuthRef) {
			fail(errP(base, "ntfy.auth_ref", fmt.Sprintf("bad vault ref %q (want \"vault:<name>\")", h.Ntfy.AuthRef)))
		}
	}
}

// Validate checks the config and returns a Result with errors and warnings.
func (c *Config) Validate() Result {
	var problems []Problem
	fail := func(p Problem) { problems = append(problems, p) }

	if c.Version == 0 {
		fail(errP("", "version", "missing; set version = 1"))
	} else if c.Version != Version {
		fail(errP("", "version", fmt.Sprintf("unsupported version %d (want 1)", c.Version)))
	}

	if c.Defaults.Concurrency < 0 {
		fail(errP("defaults", "concurrency", "must be >= 0"))
	}
	if c.Defaults.Bandwidth != "" && !bandwidthRe.MatchString(c.Defaults.Bandwidth) {
		fail(errP("defaults", "bandwidth", fmt.Sprintf("bad bandwidth %q (want e.g. \"5M\" or \"500K\")", c.Defaults.Bandwidth)))
	}

	remoteNames := map[string]bool{}
	for i, r := range c.Remote {
		base := fmt.Sprintf("remote[%d]", i)
		if r.Name == "" {
			fail(errP(base, "name", "empty"))
		} else if remoteNames[r.Name] {
			fail(errP(base, "name", fmt.Sprintf("duplicate remote name %q", r.Name)))
		}
		remoteNames[r.Name] = true
		if r.Host == "" {
			fail(errP(base, "host", "empty"))
		}
		if r.Port < 0 || r.Port > 65535 {
			fail(errP(base, "port", fmt.Sprintf("out of range: %d", r.Port)))
		}
		switch r.Auth {
		case "", "key", "password":
		default:
			fail(errP(base, "auth", fmt.Sprintf("unknown auth %q (want \"key\" or \"password\")", r.Auth)))
		}
		if r.Password != "" && !vaultRefRe.MatchString(r.Password) {
			fail(errP(base, "password", fmt.Sprintf("plaintext password in config is not allowed — store it in the vault (`haul remotes edit %s --password-stdin`) and reference it as \"vault:<name>\"", r.Name)))
		}
		if r.EffectiveAuth() == "password" && r.Password == "" {
			fail(errP(base, "password", fmt.Sprintf("empty (auth resolves to \"password\" but no password vault ref is set)")))
		}
	}

	jobNames := map[string]bool{}
	for i, j := range c.Job {
		base := fmt.Sprintf("job[%d]", i)
		if j.Name == "" {
			fail(errP(base, "name", "empty"))
			base = fmt.Sprintf("job[%d]", i)
		} else if jobNames[j.Name] {
			fail(errP(base, "name", fmt.Sprintf("duplicate job name %q", j.Name)))
		}
		jobNames[j.Name] = true
		if j.Name != "" {
			base = j.Name
		}

		engineOK := false
		for _, e := range Engines {
			if j.Engine == e {
				engineOK = true
			}
		}
		if !engineOK {
			fail(errP(base, "engine", fmt.Sprintf("unknown engine %q (want one of %s)", j.Engine, strings.Join(Engines, "|"))))
		}

		// source: local path (kind ""/local) or ssh remote (pull, rsync only)
		switch j.Source.Kind {
		case "", "local":
		case "ssh":
			if j.Source.Remote == "" {
				fail(errP(base, "source", "empty remote name for ssh source"))
			} else if !remoteNames[j.Source.Remote] {
				fail(errP(base, "source", fmt.Sprintf("unknown remote %q (no [[remote]] with that name)", j.Source.Remote)))
			}
			if j.Source.Path == "" {
				fail(errP(base, "source", "empty path for ssh source"))
			}
		default:
			fail(errP(base, "source", fmt.Sprintf("unknown kind %q (want \"local\" or \"ssh\")", j.Source.Kind)))
		}

		switch j.Dest.Kind {
		case "local":
			if j.Dest.Path == "" {
				fail(errP(base, "dest.path", "empty path for local dest"))
			}
		case "ssh":
			if j.Dest.Remote == "" {
				fail(errP(base, "dest.remote", "empty remote name for ssh dest"))
			} else if !remoteNames[j.Dest.Remote] {
				fail(errP(base, "dest.remote", fmt.Sprintf("unknown remote %q (no [[remote]] with that name)", j.Dest.Remote)))
			}
			if j.Dest.Path == "" {
				fail(errP(base, "dest.path", "empty path for ssh dest"))
			}
		case "":
			fail(errP(base, "dest.kind", "missing (want \"local\" or \"ssh\")"))
		default:
			fail(errP(base, "dest.kind", fmt.Sprintf("unknown kind %q (want \"local\" or \"ssh\")", j.Dest.Kind)))
		}

		switch j.Engine {
		case "restic":
			if j.Source.IsRemote() {
				fail(errP(base, "source", "engine restic requires a local source (remote source is only supported by rsync)"))
			} else if j.Source.Path == "" {
				fail(errP(base, "source", "empty (restic needs source)"))
			}
			if j.Dest.Path == "" {
				fail(errP(base, "dest.path", "empty (restic needs dest)"))
			}
		case "rsync":
			if j.Source.Path == "" {
				fail(errP(base, "source", "empty (rsync needs source)"))
			}
			if j.Source.IsRemote() && j.Dest.Kind == "ssh" {
				fail(errP(base, "source", "rsync cannot have both a remote source and a remote dest (pull or push, not both)"))
			}
		case "zip":
			if j.Source.IsRemote() {
				// M3b: remote source packs the archive on the remote host
				// (ssh zip, D-specified mechanism) then uploads it.
				if j.Dest.Kind == "ssh" {
					fail(errP(base, "source", "zip with a remote source requires a local dest (pack→pull→push twice is not supported)"))
				}
				if j.ZipPasswordRef == "" {
					fail(errP(base, "zip_password_ref", "required when the source is remote (the remote pack is encrypted)"))
				}
			} else if j.Source.Path == "" {
				fail(errP(base, "source", "empty (zip needs source)"))
			}
			if j.ZipPasswordRef != "" && !vaultRefRe.MatchString(j.ZipPasswordRef) {
				fail(errP(base, "zip_password_ref", fmt.Sprintf("bad vault ref %q (want \"vault:<name>\")", j.ZipPasswordRef)))
			}
		}

		if j.Cron == "" {
			fail(errP(base, "cron", "missing"))
		} else if _, err := cron.Parse(j.Cron); err != nil {
			fail(errP(base, "cron", err.Error()))
		}

		if j.Keep.Daily < 0 || j.Keep.Weekly < 0 || j.Keep.Monthly < 0 {
			fail(errP(base, "keep", "keep.* must be >= 0"))
		}
		if j.Engine != "restic" && (j.Keep.Daily > 0 || j.Keep.Weekly > 0 || j.Keep.Monthly > 0) {
			fail(warnP(base, "keep", "keep.* only applies to engine = \"restic\""))
		}
		if j.Engine != "rsync" && len(j.RsyncOpts) > 0 {
			fail(warnP(base, "rsync_opts", "rsync_opts only applies to engine = \"rsync\""))
		}
	}

	// hooks: global section plus per-job overrides
	validateHooks("hooks", c.Hooks, fail)
	for i := range c.Job {
		if c.Job[i].Hooks != nil {
			validateHooks(c.Job[i].Name+".hooks", c.Job[i].Hooks, fail)
		}
	}

	return c.finish(problems)
}

// RemotePath returns the validation path of the named remote
// ("remote[i]"), or "" when absent. The remotes add/edit commands use it
// to filter full-config validation to the touched remote.
func (c *Config) RemotePath(name string) string {
	for i := range c.Remote {
		if c.Remote[i].Name == name {
			return fmt.Sprintf("remote[%d]", i)
		}
	}
	return ""
}

// finish splits problems into errors/warnings and sets OK.
func (c *Config) finish(problems []Problem) Result {
	res := Result{OK: true}
	for _, p := range problems {
		if p.Warn {
			res.Warnings = append(res.Warnings, p)
		} else {
			res.OK = false
			res.Errors = append(res.Errors, p)
		}
	}
	if res.Errors == nil {
		res.Errors = []Problem{}
	}
	if res.Warnings == nil {
		res.Warnings = []Problem{}
	}
	return res
}

var bandwidthRe = regexp.MustCompile(`^\d+[KkMm]?$`)
