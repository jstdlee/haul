package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"haul/internal/config"
	"haul/internal/probe"
	"haul/internal/vault"
)

// doctorCheck is one named health check row.
type doctorCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check config, vault, binaries, state dir and remotes (best effort)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		checks := []doctorCheck{}

		// 1. config validation
		res := lc.cfg.Validate()
		if res.OK {
			checks = append(checks, doctorCheck{Name: "config", OK: true,
				Detail: fmt.Sprintf("%d job(s), %d remote(s)", len(lc.cfg.Job), len(lc.cfg.Remote))})
		} else {
			msg := fmt.Sprintf("%d error(s): first: %s.%s: %s", len(res.Errors),
				res.Errors[0].Path, res.Errors[0].Field, res.Errors[0].Msg)
			checks = append(checks, doctorCheck{Name: "config", OK: false, Detail: msg})
		}

		// 2. vault openable (only a hard problem when secrets are referenced)
		path := config.VaultPath(lc.cfg, lc.path)
		m, err := vault.Load(path)
		switch {
		case err == nil:
			checks = append(checks, doctorCheck{Name: "vault", OK: true,
				Detail: fmt.Sprintf("open (%d secret(s))", len(m))})
		case len(lc.cfg.SecretNames()) == 0:
			checks = append(checks, doctorCheck{Name: "vault", OK: true,
				Detail: "not needed (no secrets referenced), but: " + err.Error()})
		default:
			checks = append(checks, doctorCheck{Name: "vault", OK: false, Detail: err.Error()})
		}

		// 3. required binaries
		for _, bin := range []string{"restic", "rsync", "zip"} {
			p, err := exec.LookPath(bin)
			if err != nil {
				checks = append(checks, doctorCheck{Name: "bin/" + bin, OK: false, Detail: "not found in PATH"})
				continue
			}
			checks = append(checks, doctorCheck{Name: "bin/" + bin, OK: true, Detail: p})
		}

		// 4. state dir writable
		sd := lc.state().Dir
		wtest := filepath.Join(sd, ".doctor-write-test")
		if err := os.WriteFile(wtest, []byte("x"), 0o600); err != nil {
			checks = append(checks, doctorCheck{Name: "state_dir", OK: false, Detail: err.Error()})
		} else {
			os.Remove(wtest)
			checks = append(checks, doctorCheck{Name: "state_dir", OK: true, Detail: sd})
		}

		// 5. remotes check — best effort: unreachable remotes are reported
		// but do NOT fail doctor (they may be offline by design). Probes
		// run in parallel to keep the wall time near one timeout.
		remoteChecks := make([]doctorCheck, len(lc.cfg.Remote))
		var wg sync.WaitGroup
		for i := range lc.cfg.Remote {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				c := probe.CheckRemote(probeSpec(lc.cfg.Remote[i]), 3*time.Second)
				remoteChecks[i] = doctorCheck{Name: "remote/" + lc.cfg.Remote[i].Name,
					OK: c.Reachable(), Detail: probeSummary(c)}
			}()
		}
		wg.Wait()
		checks = append(checks, remoteChecks...)

		// overall: only the core checks decide ok (remotes are best effort)
		ok := true
		for _, c := range checks {
			if !c.OK && !strings.HasPrefix(c.Name, "remote/") {
				ok = false
			}
		}
		if jsonFlag(cmd) {
			JSONOut(map[string]any{"ok": ok, "checks": checks})
			if !ok {
				os.Exit(ExitRuntime)
			}
			return
		}
		for _, c := range checks {
			mark := "ok  "
			if !c.OK {
				mark = "FAIL"
			}
			detail := c.Detail
			if len(detail) > 90 {
				detail = detail[:90] + "…"
			}
			fmt.Printf("%s %-16s %s\n", mark, c.Name, detail)
		}
		if !ok {
			os.Exit(ExitRuntime)
		}
	},
}

// probeSpec converts a config remote into a probe spec. Password is
// filled in by the caller from the vault (the ref string itself must
// never be used as auth material).
func probeSpec(r config.Remote) probe.RemoteSpec {
	return probe.RemoteSpec{Name: r.Name, Host: r.Host, Port: r.Port, User: r.User, Key: r.Key, Auth: r.Auth}
}

// probeSummary renders a short human detail line for a check result.
func probeSummary(c probe.Check) string {
	parts := []string{}
	if c.ICMP.Status == "ok" {
		parts = append(parts, fmt.Sprintf("ping ok via %s (%.1fms)", c.ICMP.Method, c.ICMP.RTTMS))
	} else {
		parts = append(parts, "ping fail")
	}
	var on []string
	for _, p := range []string{"ssh", "rsync", "smb"} {
		if c.TCP[p] {
			on = append(on, p)
		}
	}
	if len(on) > 0 {
		parts = append(parts, "tcp: "+strings.Join(on, "+"))
	} else {
		parts = append(parts, "tcp: none")
	}
	if c.SSHBanner != "" {
		parts = append(parts, "banner: "+c.SSHBanner)
	}
	if c.SFTP.Status != "" {
		parts = append(parts, "sftp "+c.SFTP.Status)
	}
	if c.SmbDialect != "" {
		parts = append(parts, c.SmbDialect)
	}
	if len(c.Errors) > 0 {
		parts = append(parts, c.Errors[0])
	}
	return strings.Join(parts, "; ")
}

func init() {
	doctorCmd.Flags().Bool("json", false, "machine output")
}
