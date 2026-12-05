package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"haul/internal/config"
	"haul/internal/exec"
	"haul/internal/hooks"
	"haul/internal/state"
	"haul/internal/vault"
)

var runCmd = &cobra.Command{
	Use:   "run <job>",
	Short: "Run a job (--dry-run prints the exact argv, nothing executes)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		j := lc.cfg.JobByName(args[0])
		if j == nil {
			Failf(ExitUsage, "no job named %q", args[0])
		}
		dry, _ := cmd.Flags().GetBool("dry-run")
		doRun(cmd, lc, *j, dry)
	},
}

// preRunError is a failure that happens before any execution (no history
// entry is written); it carries the CLI exit code and message.
type preRunError struct {
	code int
	msg  string
}

func (e *preRunError) Error() string { return e.msg }

// doRun is the `haul run` entry: dry-run prints argv; real runs delegate
// to runJobReal and translate errors into the documented exit codes.
// Output format must stay identical to M1.
func doRun(cmd *cobra.Command, lc loadCfg, j config.Job, dry bool) {
	var remote *config.Remote
	if j.Dest.Kind == "ssh" {
		remote = lc.cfg.RemoteByName(j.Dest.Remote)
		if remote == nil {
			Failf(ExitUsage, "job %q: unknown remote %q", j.Name, j.Dest.Remote)
		}
	}
	var srcRemote *config.Remote
	if j.Source.IsRemote() {
		srcRemote = lc.cfg.RemoteByName(j.Source.Remote)
		if srcRemote == nil {
			Failf(ExitUsage, "job %q: unknown source remote %q", j.Name, j.Source.Remote)
		}
	}

	plan, err := exec.Build(j, remote, srcRemote, lc.cfg.Defaults.Bandwidth, lc.secretLookup())
	if err != nil {
		if isVaultErr(err) {
			Failf(ExitVault, "%v", err)
		}
		Failf(ExitUsage, "%v", err)
	}

	if dry {
		out := plan.ArgvForOutput()
		if jsonFlag(cmd) {
			JSONOut(map[string]any{
				"job":    j.Name,
				"engine": j.Engine,
				"argv":   out,
				"env":    plan.RedactEnv(),
			})
			return
		}
		fmt.Printf("dry-run %s (%s): nothing executes\n", j.Name, j.Engine)
		if plan.RemoteNote != "" {
			fmt.Println("  # " + plan.RemoteNote)
		}
		for _, argv := range out {
			fmt.Println("  " + shellQuote(argv))
			fmt.Println("  " + jsonLine(argv))
		}
		return
	}

	entry, err := runJobReal(lc, j, "manual")
	if err != nil {
		var pre *preRunError
		if errors.As(err, &pre) {
			Failf(pre.code, "%s", pre.msg)
		}
		Failf(ExitRuntime, "%v", err)
	}

	if jsonFlag(cmd) {
		JSONOut(map[string]any{
			"job":         j.Name,
			"engine":      j.Engine,
			"status":      entry.Status,
			"exit":        entry.Exit,
			"duration_ms": entry.DurationMS,
			"bytes":       entry.Bytes,
			"snapshot":    entry.Snapshot,
			"error":       entry.Error,
		})
	} else {
		fmt.Printf("%s: %s (%d ms, exit %d)\n", j.Name, entry.Status, entry.DurationMS, entry.Exit)
		if entry.Error != "" {
			fmt.Println("error:", entry.Error)
		}
	}

	if entry.Status != "ok" || entry.Exit != 0 {
		os.Exit(ExitRuntime)
	}
}

// runJobReal builds the plan, runs the job for real, appends history and
// fires hooks. Shared by `haul run` and the daemon; it never exits the
// process. trigger is "" for manual runs and "schedule" for daemon runs.
//
// Pre-run failures (plan build, restic password, unknown remote, lock
// busy) return a *preRunError with no history entry; run failures return
// the recorded entry as the first value.
func runJobReal(lc loadCfg, j config.Job, trigger string) (*state.Entry, error) {
	if j.Dest.Kind == "ssh" && lc.cfg.RemoteByName(j.Dest.Remote) == nil {
		return nil, &preRunError{ExitUsage, fmt.Sprintf("job %q: unknown remote %q", j.Name, j.Dest.Remote)}
	}

	var remote *config.Remote
	if j.Dest.Kind == "ssh" {
		remote = lc.cfg.RemoteByName(j.Dest.Remote)
	}
	var srcRemote *config.Remote
	if j.Source.IsRemote() {
		srcRemote = lc.cfg.RemoteByName(j.Source.Remote)
		if srcRemote == nil {
			return nil, &preRunError{ExitUsage, fmt.Sprintf("job %q: unknown source remote %q", j.Name, j.Source.Remote)}
		}
	}
	plan, err := exec.Build(j, remote, srcRemote, lc.cfg.Defaults.Bandwidth, lc.secretLookup())
	if err != nil {
		if isVaultErr(err) {
			return nil, &preRunError{ExitVault, err.Error()}
		}
		return nil, &preRunError{ExitUsage, err.Error()}
	}

	// restic real run must have a password: otherwise restic prompts and hangs.
	if j.Engine == "restic" {
		if _, has := plan.Env["RESTIC_PASSWORD"]; !has {
			return nil, &preRunError{ExitRuntime,
				fmt.Sprintf("no restic password: set HAUL_RESTIC_PASSWORD or vault secret \"restic:%s\"", j.Name)}
		}
	}

	// re-entrancy: fail fast if the job is already running
	lock, err := lc.state().Acquire(j.Name)
	if err != nil {
		if err == state.ErrBusy {
			return nil, &preRunError{ExitLockBusy, fmt.Sprintf("job %q: already running (lock busy)", j.Name)}
		}
		return nil, &preRunError{ExitRuntime, err.Error()}
	}
	defer lock.Release()

	logw, err := lc.state().LogFile(j.Name)
	if err != nil {
		return nil, &preRunError{ExitRuntime, fmt.Sprintf("open run log: %v", err)}
	}
	defer logw.Close()

	start := time.Now()
	res, rerr := plan.Run(logw, lc.secretLookup())
	if res == nil {
		return nil, &preRunError{ExitRuntime, fmt.Sprintf("%v", rerr)}
	}

	entry := state.Entry{
		TS:         start.UTC().Format(time.RFC3339),
		Job:        j.Name,
		Engine:     j.Engine,
		Status:     "ok",
		Exit:       res.Exit,
		DurationMS: res.Duration.Milliseconds(),
		Bytes:      res.Bytes,
		Snapshot:   res.Snapshot,
		ZipCipher:  res.ZipCipher,
		Trigger:    trigger,
	}
	if res.Err != nil {
		entry.Status = "failed"
		entry.Error = res.Err.Error()
	}
	if err := lc.state().Append(entry); err != nil {
		return nil, &preRunError{ExitRuntime, fmt.Sprintf("append history: %v", err)}
	}

	fireHooks(lc, j, entry)
	return &entry, nil
}

// fireHooks runs the notify pipeline for a finished run (failure always,
// recovery on first ok after ≥1 failure) and prints per-channel problems
// to stderr. Hook failures never change the run's exit code.
func fireHooks(lc loadCfg, j config.Job, e state.Entry) {
	h := hooks.Effective(lc.cfg.Hooks, j.Hooks)
	if h == nil {
		return
	}
	if _, sent, err := hooks.AfterRun(lc.state().Dir, h, lc.secretLookup(), e); err != nil {
		fmt.Fprintf(os.Stderr, "hooks: %v\n", err)
	} else {
		for ch, serr := range sent {
			if serr != nil {
				fmt.Fprintf(os.Stderr, "hook %s: %v\n", ch, serr)
			}
		}
	}
}

func isVaultErr(err error) bool {
	_, ok := err.(*vault.UnavailableError)
	return ok
}

// jsonLine renders an argv line as a JSON array (exact argv form).
func jsonLine(argv []string) string {
	b, err := marshalCompact(argv)
	if err != nil {
		return "?"
	}
	return string(b)
}

// shellQuote renders an argv line in shell form (no secrets reach here —
// exec.Build redacted output happens before printing).
func shellQuote(argv []string) string {
	var b strings.Builder
	for i, a := range argv {
		if i > 0 {
			b.WriteByte(' ')
		}
		if a == "" {
			b.WriteString("''")
		} else if strings.ContainsAny(a, " \t\"'$\n\\") {
			b.WriteByte('"')
			b.WriteString(strings.ReplaceAll(strings.ReplaceAll(a, "\\", "\\\\"), "\"", "\\\""))
			b.WriteByte('"')
		} else {
			b.WriteString(a)
		}
	}
	return b.String()
}

func init() {
	runCmd.Flags().Bool("dry-run", false, "print the exact argv, execute nothing")
	runCmd.Flags().Bool("json", false, "machine output")
}
