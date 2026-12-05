package config

import (
	"os"
	"strings"
	"testing"
)

func jobMods(mod func(*Job)) func(*Config) {
	return func(c *Config) { mod(&c.Job[0]) }
}

func TestValidate(t *testing.T) {
	base := func() *Config {
		return &Config{
			Version: 1,
			Remote:  []Remote{{Name: "nas", Host: "192.168.8.10", Port: 22, User: "u", Key: "~/.ssh/id_ed25519"}},
			Job: []Job{{
				Name:   "dev",
				Engine: "rsync",
				Source: Source{Path: "/home/leilei/dev"},
				Dest:   Dest{Kind: "ssh", Remote: "nas", Path: "/backups/dev"},
				Cron:   "0 4 * * *",
			}},
		}
	}

	cases := []struct {
		name      string
		modify    func(*Config)
		wantOK    bool
		wantErrIn string // substring expected in some error msg
	}{
		{"valid base", func(c *Config) {}, true, ""},
		{"version 2", func(c *Config) { c.Version = 2 }, false, "unsupported version"},
		{"version missing", func(c *Config) { c.Version = 0 }, false, "missing"},
		{"dup job names", jobMods(func(j *Job) {}), true, ""}, // untouched
		{"dup remote names", func(c *Config) {
			c.Remote = append(c.Remote, Remote{Name: "nas", Host: "other"})
		}, false, "duplicate remote name"},
		{"dup job name", func(c *Config) {
			c.Job = append(c.Job, Job{Name: "dev", Engine: "zip", Source: Source{Path: "/x"}, Dest: Dest{Kind: "local", Path: "/y"}, Cron: "* * * * *"})
		}, false, "duplicate job name"},
		{"bad engine", jobMods(func(j *Job) { j.Engine = "tar" }), false, "unknown engine"},
		{"bad dest kind", jobMods(func(j *Job) { j.Dest.Kind = "s3" }), false, "unknown kind"},
		{"missing dest kind", jobMods(func(j *Job) { j.Dest.Kind = "" }), false, "dest.kind"},
		{"unknown ssh remote", jobMods(func(j *Job) { j.Dest.Remote = "nope" }), false, "unknown remote"},
		{"empty ssh remote", jobMods(func(j *Job) { j.Dest.Remote = "" }), false, "empty remote name"},
		{"local dest ok", jobMods(func(j *Job) { j.Dest = Dest{Kind: "local", Path: "/mnt/usb"} }), true, ""},
		{"bad cron", jobMods(func(j *Job) { j.Cron = "0 4 * *" }), false, "cron"},
		{"non-cron garbage", jobMods(func(j *Job) { j.Cron = "daily" }), false, "cron"},
		{"restic needs source", jobMods(func(j *Job) { j.Engine = "restic"; j.Source = Source{} }), false, "restic needs source"},
		{"restic needs dest", jobMods(func(j *Job) { j.Engine = "restic"; j.Dest.Path = "" }), false, "dest.path"},
		{"empty job name", jobMods(func(j *Job) { j.Name = "" }), false, "name"},
		{"empty remote name", func(c *Config) { c.Remote[0].Name = "" }, false, "name"},
		{"empty remote host", func(c *Config) { c.Remote[0].Host = "" }, false, "host"},
		{"bad port", func(c *Config) { c.Remote[0].Port = 99999 }, false, "port"},
		{"negative keep", jobMods(func(j *Job) { j.Keep = Keep{Daily: -1} }), false, "keep"},
		{"negative concurrency", func(c *Config) { c.Defaults.Concurrency = -2 }, false, "concurrency"},
		{"bad bandwidth", func(c *Config) { c.Defaults.Bandwidth = "fast" }, false, "bandwidth"},
		{"good bandwidth", func(c *Config) { c.Defaults.Bandwidth = "5M" }, true, ""},
		{"bad vault ref", jobMods(func(j *Job) { j.Engine = "zip"; j.ZipPasswordRef = "vaultdev" }), false, "vault ref"},
		{"good vault ref", jobMods(func(j *Job) { j.Engine = "zip"; j.ZipPasswordRef = "vault:dev-zip" }), true, ""},
		{"keep on rsync warns", jobMods(func(j *Job) { j.Keep = Keep{Daily: 3} }), true, ""},
	}

	for _, c := range cases {
		cfg := base()
		c.modify(cfg)
		res := cfg.Validate()
		if res.OK != c.wantOK {
			var msgs []string
			for _, e := range res.Errors {
				msgs = append(msgs, e.Field+": "+e.Msg)
			}
			t.Errorf("case %q: ok = %v, want %v (errors: %s)", c.name, res.OK, c.wantOK, strings.Join(msgs, "; "))
		}
		if c.wantErrIn != "" {
			found := false
			for _, e := range res.Errors {
				if strings.Contains(e.Field+" "+e.Msg, c.wantErrIn) {
					found = true
				}
			}
			if !found {
				t.Errorf("case %q: no error contains %q (errors: %v)", c.name, c.wantErrIn, res.Errors)
			}
		}
	}
}

func TestValidateLoadRoundTrip(t *testing.T) {
	// TOML sample from the spec parses and validates.
	tomlDoc := `
version = 1
[defaults]
concurrency = 2
[[remote]]
name = "nas"
host = "192.168.8.10"
port = 22
user = "leilei"
key = "~/.ssh/id_ed25519"
[[job]]
name = "dev-repos"
engine = "restic"
source = "/home/leilei/dev"
dest = { kind = "ssh", remote = "nas", path = "/volume1/backups/dev-repo" }
cron = "0 4 30 * *"
excludes = ["*.tmp", "node_modules/"]
keep = { daily = 7, weekly = 4, monthly = 6 }
`
	path := t.TempDir() + "/haul.toml"
	if err := os.WriteFile(path, []byte(tomlDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	res := cfg.Validate()
	if !res.OK {
		t.Fatalf("expected ok, errors: %+v", res.Errors)
	}
	if len(cfg.Job) != 1 || cfg.Job[0].Name != "dev-repos" {
		t.Fatalf("job not parsed: %+v", cfg.Job)
	}
	if cfg.Job[0].Dest.Remote != "nas" || cfg.Job[0].Keep.Daily != 7 {
		t.Fatalf("dest/keep not parsed: %+v", cfg.Job[0])
	}
}

func TestSecretNames(t *testing.T) {
	c := &Config{Job: []Job{{Name: "z", Engine: "zip", ZipPasswordRef: "vault:dev-zip"}}}
	got := c.SecretNames()
	if len(got) != 1 || got[0] != "dev-zip" {
		t.Errorf("SecretNames = %v, want [dev-zip]", got)
	}
}
