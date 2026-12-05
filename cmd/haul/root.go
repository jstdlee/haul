// Package haul implements the haul CLI (cobra root + subcommands).
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/BurntSushi/toml"

	"haul/internal/config"
	"haul/internal/state"
	"haul/internal/vault"
)

// Version is the CLI version. Overridable at build time:
//   go build -ldflags "-X haul/cmd/haul.Version=v1.2.3" ./cmd/haul
var Version = "dev"

// Exit codes (documented contract).
const (
	ExitOK       = 0 // success
	ExitUsage    = 1 // validation / usage error
	ExitRuntime  = 2 // runtime failure (run failed, not implemented)
	ExitLockBusy = 3 // job lock busy
	ExitVault    = 4 // vault unavailable
)

// Output helpers -------------------------------------------------------------

// JSONOut prints v as indented JSON.
func JSONOut(v any) {
	b, err := marshalIndent(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, "json marshal:", err)
		os.Exit(ExitUsage)
	}
	fmt.Println(string(b))
}

func marshalIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// Failf prints to stderr and exits with the given code.
func Failf(code int, format string, args ...any) {
	fmt.Fprintf(os.Stderr, "haul: "+format+"\n", args...)
	os.Exit(code)
}

// Current config helpers -----------------------------------------------------

type loadCfg struct {
	cfg  *config.Config
	path string
}

// mustLoadConfig loads the config or exits 1.
func mustLoadConfig() loadCfg {
	p := config.Path()
	cfg, err := config.Load(p)
	if err != nil {
		Failf(ExitUsage, "%v", err)
	}
	cfg.Normalize()
	return loadCfg{cfg: cfg, path: p}
}

// openState opens the state store for the loaded config.
func (lc loadCfg) state() *state.Store {
	dir, err := config.StateDir(lc.cfg, lc.path)
	if err != nil {
		Failf(ExitRuntime, "%v", err)
	}
	s, err := state.New(dir)
	if err != nil {
		Failf(ExitRuntime, "%v", err)
	}
	return s
}

// secretLookup returns a vault secret lookup function bound to this config.
func (lc loadCfg) secretLookup() execSecretFunc {
	path := config.VaultPath(lc.cfg, lc.path)
	return func(name string) (string, error) {
		m, err := vault.Load(path)
		if err != nil {
			return "", err
		}
		v, ok := m[name]
		if !ok {
			return "", fmt.Errorf("secret %q not found in vault", name)
		}
		return v, nil
	}
}

type execSecretFunc = func(string) (string, error)

// parseJobTOML decodes a --toml value ("...string" or "@file") into a Job.
func parseJobTOML(v string) (config.Job, error) {
	data := v
	if strings.HasPrefix(v, "@") {
		b, err := os.ReadFile(strings.TrimPrefix(v, "@"))
		if err != nil {
			return config.Job{}, fmt.Errorf("read --toml file: %w", err)
		}
		data = string(b)
	}
	var j config.Job
	if err := toml.Unmarshal([]byte(data), &j); err != nil {
		return config.Job{}, fmt.Errorf("parse job toml: %w", err)
	}
	return j, nil
}

// Root command ---------------------------------------------------------------

var rootCmd = &cobra.Command{
	Use:           "haul",
	Short:         "Haul manages backup schedules (config, cron, execution).",
	SilenceUsage: true,
	// SilenceErrors stays off: unknown flags / usage errors must print (D rule 2026-12-05).
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if p, _ := cmd.Flags().GetString("config"); p != "" {
			os.Setenv("HAUL_CONFIG", p)
		}
		return nil
	},
	CompletionOptions: cobra.CompletionOptions{
		DisableDefaultCmd: true,
		HiddenDefaultCmd:  true,
	},
}

func init() {
	rootCmd.PersistentFlags().String("config", "", "config file path (default $HAUL_CONFIG or ~/.config/haul/haul.toml)")
	versionCmd.Flags().Bool("json", false, "machine output")
	rootCmd.AddCommand(versionCmd, configCmd, validateCmd, jobsCmd, remotesCmd, planCmd, runCmd, logCmd, errorsCmd, secretCmd, daemonCmd, hookCmd, doctorCmd, guiCmd)
}

// Execute runs the CLI.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		os.Exit(ExitUsage)
	}
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the haul version",
	Run: func(cmd *cobra.Command, args []string) {
		if jsonFlag(cmd) {
			JSONOut(map[string]string{"version": Version})
			return
		}
		fmt.Println("haul " + Version)
	},
}

// jsonFlag reports the --json flag on any command.
func jsonFlag(cmd *cobra.Command) bool {
	f := cmd.Flags().Lookup("json")
	return f != nil && f.Value.String() == "true"
}
