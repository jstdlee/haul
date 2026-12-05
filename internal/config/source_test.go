package config

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	toml "github.com/BurntSushi/toml"
)

// --- Source: TOML string + table forms -------------------------------------------

func TestSourceTOMLForms(t *testing.T) {
	var c struct {
		Job []Job `toml:"job"`
	}
	doc := `
[[job]]
name = "local-one"
engine = "rsync"
source = "/data/photos"
dest = { kind = "local", path = "/out" }
cron = "* * * * *"

[[job]]
name = "pull-one"
engine = "rsync"
source = { kind = "ssh", remote = "nas", path = "/volume1/photos" }
dest = { kind = "local", path = "/out" }
cron = "* * * * *"
`
	if _, err := toml.Decode(doc, &c); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(c.Job) != 2 {
		t.Fatalf("jobs = %d", len(c.Job))
	}
	if c.Job[0].Source.IsRemote() || c.Job[0].Source.Path != "/data/photos" {
		t.Errorf("local source = %+v", c.Job[0].Source)
	}
	if !c.Job[1].Source.IsRemote() || c.Job[1].Source.Remote != "nas" || c.Job[1].Source.Path != "/volume1/photos" {
		t.Errorf("ssh source = %+v", c.Job[1].Source)
	}

	// marshal back: local → quoted string, ssh → inline table
	out, err := toml.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, `source = "/data/photos"`) {
		t.Errorf("local source not marshaled as string:\n%s", s)
	}
	if !strings.Contains(s, `source = { kind = "ssh", remote = "nas", path = "/volume1/photos" }`) {
		t.Errorf("ssh source not marshaled as inline table:\n%s", s)
	}

	// re-decode the marshaled doc: identical values (roundtrip)
	var c2 struct {
		Job []Job `toml:"job"`
	}
	if err := toml.Unmarshal(out, &c2); err != nil {
		t.Fatalf("re-decode: %v", err)
	}
	if c2.Job[1].Source != c.Job[1].Source {
		t.Errorf("roundtrip mismatch: %+v vs %+v", c2.Job[1].Source, c.Job[1].Source)
	}
}

// --- Source: JSON forms ------------------------------------------------------------

func TestSourceJSON(t *testing.T) {
	local, _ := json.Marshal(Source{Path: "/a/b"})
	if string(local) != `"/a/b"` {
		t.Errorf("local source json = %s", local)
	}
	ssh, _ := json.Marshal(Source{Kind: "ssh", Remote: "nas", Path: "/p"})
	if !strings.Contains(string(ssh), `"kind":"ssh"`) || !strings.Contains(string(ssh), `"remote":"nas"`) {
		t.Errorf("ssh source json = %s", ssh)
	}
	var back Source
	if err := json.Unmarshal(ssh, &back); err != nil || back != (Source{Kind: "ssh", Remote: "nas", Path: "/p"}) {
		t.Errorf("ssh unmarshal = %+v err %v", back, err)
	}
	if err := json.Unmarshal(local, &back); err != nil || back.Path != "/a/b" {
		t.Errorf("local unmarshal = %+v err %v", back, err)
	}
}

// --- Remote auth + password validation ----------------------------------------------

func TestValidateRemoteAuth(t *testing.T) {
	cases := []struct {
		name      string
		mod       func(*Remote)
		wantOK    bool
		wantErrIn string
	}{
		{"key remote ok", func(r *Remote) { r.Key = "~/.ssh/id_ed25519" }, true, ""},
		{"password remote ok", func(r *Remote) { r.Password = "vault:remote-nas" }, true, ""},
		{"explicit auth key with key", func(r *Remote) { r.Key = "~/.ssh/k"; r.Auth = "key" }, true, ""},
		{"explicit auth password with ref", func(r *Remote) { r.Password = "vault:pw"; r.Auth = "password" }, true, ""},
		{"unknown auth", func(r *Remote) { r.Key = "~/.ssh/k"; r.Auth = "kerberos" }, false, "unknown auth"},
		{"plaintext password", func(r *Remote) { r.Password = "hunter2" }, false, "plaintext password"},
		{"auth password without ref", func(r *Remote) { r.Auth = "password" }, false, "password vault ref"},
		{"default resolves to password", func(r *Remote) {}, false, "password vault ref"},
	}
	for _, tc := range cases {
		cfg := &Config{
			Version: 1,
			Remote:  []Remote{{Name: "nas", Host: "h", Port: 22, User: "u"}},
		}
		tc.mod(&cfg.Remote[0])
		res := cfg.Validate()
		if res.OK != tc.wantOK {
			t.Errorf("case %q: ok = %v (errors %+v)", tc.name, res.OK, res.Errors)
		}
		if tc.wantErrIn != "" {
			found := false
			for _, e := range res.Errors {
				if strings.Contains(e.Field+" "+e.Msg, tc.wantErrIn) {
					found = true
				}
			}
			if !found {
				t.Errorf("case %q: no error contains %q", tc.name, tc.wantErrIn)
			}
		}
	}
}

// --- Remote source per-engine rules ---------------------------------------------------

func basePullConfig(engine string, src Source, dest Dest) *Config {
	return &Config{
		Version: 1,
		Remote: []Remote{
			{Name: "nas", Host: "h", Port: 22, User: "u", Key: "~/.ssh/k"},
		},
		Job: []Job{{
			Name:   "pull",
			Engine: engine,
			Source: src,
			Dest:   dest,
			Cron:   "* * * * *",
		}},
	}
}

func TestValidateRemoteSource(t *testing.T) {
	sshSrc := Source{Kind: "ssh", Remote: "nas", Path: "/volume1/photos"}

	// rsync pull to local dest: ok
	if res := basePullConfig("rsync", sshSrc, Dest{Kind: "local", Path: "/out"}).Validate(); !res.OK {
		t.Errorf("rsync pull should validate: %+v", res.Errors)
	}
	// unknown source remote → error
	bad := basePullConfig("rsync", Source{Kind: "ssh", Remote: "nope", Path: "/p"}, Dest{Kind: "local", Path: "/out"})
	if res := bad.Validate(); res.OK {
		t.Errorf("unknown source remote should fail")
	} else if !strings.Contains(res.Errors[0].Msg, "unknown remote") {
		t.Errorf("wrong error: %+v", res.Errors[0])
	}
	// rsync remote source + remote dest → error
	both := basePullConfig("rsync", sshSrc, Dest{Kind: "ssh", Remote: "nas", Path: "/d"})
	if res := both.Validate(); res.OK {
		t.Errorf("remote source + remote dest should fail")
	} else if !strings.Contains(res.Errors[0].Msg, "not both") {
		t.Errorf("wrong error: %+v", res.Errors[0])
	}
	// M3b: zip with remote source validates OK — local dest AND remote
	// dest (pack remote → upload remote), with or without a password ref.
	for _, dest := range []Dest{
		{Kind: "local", Path: "/out"},
		{Kind: "ssh", Remote: "nas", Path: "/d"},
	} {
		cfg := basePullConfig("zip", sshSrc, dest)
		if res := cfg.Validate(); !res.OK {
			t.Errorf("zip remote source → %+v dest should validate: %+v", dest.Kind, res.Errors)
		}
	}
	withPw := basePullConfig("zip", sshSrc, Dest{Kind: "ssh", Remote: "nas", Path: "/d"})
	withPw.Job[0].ZipPasswordRef = "vault:zip-pw"
	if res := withPw.Validate(); !res.OK {
		t.Errorf("zip remote source + password ref should validate: %+v", res.Errors)
	}

	// restic with remote source → engine error
	for _, engine := range []string{"restic"} {
		cfg := basePullConfig(engine, sshSrc, Dest{Kind: "local", Path: "/out"})
		res := cfg.Validate()
		if res.OK {
			t.Errorf("%s with remote source should fail", engine)
			continue
		}
		want := "engine " + engine + " requires a local source"
		found := false
		for _, e := range res.Errors {
			if strings.Contains(e.Msg, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no error contains %q: %+v", engine, want, res.Errors)
		}
	}
	// empty ssh source path → error
	cfg := basePullConfig("rsync", Source{Kind: "ssh", Remote: "nas"}, Dest{Kind: "local", Path: "/out"})
	if res := cfg.Validate(); res.OK {
		t.Errorf("empty ssh source path should fail")
	}
}

// --- Remote password refs appear in SecretNames -------------------------------------

func TestSecretNamesRemotePassword(t *testing.T) {
	c := &Config{Remote: []Remote{{Name: "nas", Password: "vault:remote-nas", Key: "~/.ssh/k"}}}
	got := c.SecretNames()
	if len(got) != 1 || got[0] != "remote-nas" {
		t.Errorf("SecretNames = %v, want [remote-nas]", got)
	}
}

// --- Save/load roundtrip with password ref + remote source ---------------------------

func TestSaveLoadRemotePasswordRef(t *testing.T) {
	cfg := &Config{
		Version: 1,
		Remote: []Remote{
			{Name: "nas", Host: "h", Port: 22, User: "u", Password: "vault:remote-nas"},
		},
		Job: []Job{{
			Name:   "pull",
			Engine: "rsync",
			Source: Source{Kind: "ssh", Remote: "nas", Path: "/photos"},
			Dest:   Dest{Kind: "local", Path: "/out"},
			Cron:   "* * * * *",
		}},
	}
	path := t.TempDir() + "/haul.toml"
	if err := cfg.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	// the vault ref stays in the file (it is a reference, not a secret)
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `password = "vault:remote-nas"`) {
		t.Errorf("password ref missing from saved config:\n%s", data)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Remote[0].Password != "vault:remote-nas" {
		t.Errorf("password ref = %q", loaded.Remote[0].Password)
	}
	if !loaded.Job[0].Source.IsRemote() {
		t.Errorf("source lost in roundtrip: %+v", loaded.Job[0].Source)
	}
	if res := loaded.Validate(); !res.OK {
		t.Errorf("reloaded config should validate: %+v", res.Errors)
	}
}
