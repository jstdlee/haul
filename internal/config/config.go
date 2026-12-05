// Package config defines the Haul TOML configuration model, loading,
// saving, and validation.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	toml "github.com/BurntSushi/toml"
)

// Version is the config schema version haul understands.
const Version = 1

// Engines is the set of supported backup engines.
var Engines = []string{"restic", "rsync", "zip"}

// Dest describes where a job's backup goes.
type Dest struct {
	Kind   string `toml:"kind" json:"kind"`     // "local" | "ssh"
	Remote string `toml:"remote" json:"remote"` // references [[remote]].name when kind = "ssh"
	Path   string `toml:"path" json:"path"`
}

// Keep holds restic retention policy.
type Keep struct {
	Daily   int `toml:"daily" json:"daily"`
	Weekly  int `toml:"weekly" json:"weekly"`
	Monthly int `toml:"monthly" json:"monthly"`
}

// Job is one backup job.
type Job struct {
	Name           string   `toml:"name"`
	Engine         string   `toml:"engine"`
	Source         string   `toml:"source"`
	Dest           Dest     `toml:"dest"`
	Cron           string   `toml:"cron"`
	Paused         bool     `toml:"paused"`
	Excludes       []string `toml:"excludes"`
	Keep           Keep     `toml:"keep"`
	RsyncOpts      []string `toml:"rsync_opts"`
	ZipPasswordRef string   `toml:"zip_password_ref"`
	Hooks          *Hooks   `toml:"hooks"` // optional per-job hook override (M2)
}

// Remote is an ssh destination host.
type Remote struct {
	Name string `toml:"name" json:"name"`
	Host string `toml:"host" json:"host"`
	Port int    `toml:"port" json:"port"`
	User string `toml:"user" json:"user"`
	Key  string `toml:"key" json:"key,omitempty"`
}

// Defaults holds global defaults.
type Defaults struct {
	Concurrency int    `toml:"concurrency"`
	Bandwidth   string `toml:"bandwidth"`
	StateDir    string `toml:"state_dir"`
}

// Vault is the encrypted-secrets section.
type Vault struct {
	Path string `toml:"path"`
}

// HookWeb fires an HTTP POST carrying the event JSON to URL, with any
// custom headers. Header values may be "vault:<name>" refs (resolved at
// fire time, values never logged).
type HookWeb struct {
	URL     string            `toml:"url" json:"url"`
	Headers map[string]string `toml:"headers" json:"headers,omitempty"`
}

// HookTelegram sends a one-line summary via the Telegram bot API.
type HookTelegram struct {
	ChatID   string `toml:"chat_id" json:"chat_id"`
	TokenRef string `toml:"token_ref" json:"token_ref,omitempty"` // vault:<name>
}

// HookNtfy POSTs a summary to an ntfy topic (Title + Authorization headers).
type HookNtfy struct {
	URL     string `toml:"url" json:"url"`
	AuthRef string `toml:"auth_ref" json:"auth_ref,omitempty"` // vault:<name>; value is "Bearer x" or "user:pass"
}

// Hooks groups the notification channels. Present as [hooks] (global) and
// optionally per-job; a per-job channel overrides the global one for that
// job (per-channel merge — see hooks.Effective).
type Hooks struct {
	Web      *HookWeb      `toml:"web" json:"web,omitempty"`
	Telegram *HookTelegram `toml:"telegram" json:"telegram,omitempty"`
	Ntfy     *HookNtfy     `toml:"ntfy" json:"ntfy,omitempty"`
}

// Config is the whole haul.toml document.
type Config struct {
	Version  int       `toml:"version"`
	Defaults Defaults  `toml:"defaults"`
	Remote   []Remote  `toml:"remote"`
	Job      []Job     `toml:"job"`
	Hooks    *Hooks    `toml:"hooks"`
	Vault    Vault     `toml:"vault"`
}

// Load parses the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := toml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	return &c, nil
}

// Save writes the config back to disk (0600 — it may reference secret names).
func (c *Config) Save(path string) error {
	data, err := toml.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// Path returns the config file path: $HAUL_CONFIG or ~/.config/haul/haul.toml.
func Path() string {
	if p := os.Getenv("HAUL_CONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "haul", "haul.toml")
	}
	return filepath.Join(home, ".config", "haul", "haul.toml")
}

// DefaultDir returns the directory containing the config file.
func DefaultDir() string {
	return filepath.Dir(Path())
}

// StateDir returns the state directory: config defaults.state_dir if set,
// else "<config dir>/state". The dir is created if missing.
func StateDir(cfg *Config, configPath string) (string, error) {
	dir := ""
	if cfg != nil && cfg.Defaults.StateDir != "" {
		if filepath.IsAbs(cfg.Defaults.StateDir) {
			dir = cfg.Defaults.StateDir
		} else {
			dir = filepath.Join(filepath.Dir(configPath), cfg.Defaults.StateDir)
		}
	} else {
		dir = filepath.Join(filepath.Dir(configPath), "state")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create state dir: %w", err)
	}
	return dir, nil
}

// VaultPath returns the vault file path: [vault].path if set, else
// "vault.enc" next to the config file.
func VaultPath(cfg *Config, configPath string) string {
	if cfg != nil && cfg.Vault.Path != "" {
		if filepath.IsAbs(cfg.Vault.Path) {
			return cfg.Vault.Path
		}
		return filepath.Join(filepath.Dir(configPath), cfg.Vault.Path)
	}
	return filepath.Join(filepath.Dir(configPath), "vault.enc")
}

// RemoteByName returns the remote with the given name.
func (c *Config) RemoteByName(name string) *Remote {
	for i := range c.Remote {
		if c.Remote[i].Name == name {
			return &c.Remote[i]
		}
	}
	return nil
}

// JobByName returns the job with the given name.
func (c *Config) JobByName(name string) *Job {
	for i := range c.Job {
		if c.Job[i].Name == name {
			return &c.Job[i]
		}
	}
	return nil
}

// Sample is a commented sample config written by `haul config init`.
const Sample = `# haul configuration — single source of truth for backup schedules.
# Docs: see SPEC.md. Secrets are referenced as "vault:<name>" and stored
# encrypted in vault.enc (see [vault] below).

version = 1

[defaults]
concurrency = 1          # max parallel jobs
bandwidth = ""           # e.g. "5M" KB/s limit for rsync, empty = unlimited
state_dir = ""           # default: same dir as this config, "state/" below it

# [[remote]]              # ssh destination hosts
# name = "nas"
# host = "192.168.8.10"
# port = 22
# user = "leilei"
# key = "~/.ssh/id_ed25519"   # optional

# [[job]]
# name = "dev-repos"
# engine = "restic"           # restic | rsync | zip
# source = "/home/leilei/dev"
# dest = { kind = "ssh", remote = "nas", path = "/volume1/backups/dev-repo" }
#                             # or { kind = "local", path = "/mnt/usb/x" }
# cron = "0 4 * * *"          # 5-field cron: minute hour dom month dow
# paused = false
# excludes = ["*.tmp", "node_modules/"]   # optional
# keep = { daily = 7, weekly = 4, monthly = 6 }   # restic only, optional
# rsync_opts = ["--delete"]   # rsync only, optional
# zip_password_ref = "vault:dev-zip"      # zip engine only, optional vault ref

# [hooks]                     # optional, fired on success/failure/recovery (M2)
# web = { url = "https://example/hook", headers = { Authorization = "Bearer vault:webhook" } }

# [vault]                     # optional encrypted secrets store (age, 0600)
# path = ""                   # default: vault.enc next to this config
`

// Normalize applies defaults and small fixes in place.
func (c *Config) Normalize() {
	if c.Version == 0 {
		c.Version = Version
	}
	for i := range c.Remote {
		if c.Remote[i].Port == 0 {
			c.Remote[i].Port = 22
		}
	}
}

// ExpandTilde expands a leading ~ to the user's home directory.
func ExpandTilde(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
