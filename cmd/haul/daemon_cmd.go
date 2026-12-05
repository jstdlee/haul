package main

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"haul/internal/config"
	"haul/internal/daemon"
	"haul/internal/state"
)

// tickInterval is how often the daemon wakes to compute due jobs.
const tickInterval = 30 * time.Second

var daemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Run the scheduler daemon (foreground; 30s ticks; SIGINT/SIGTERM stops it)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		once, _ := cmd.Flags().GetBool("once")
		if once {
			runOnce(cmd, lc)
			return
		}
		runLoop(lc)
	},
}

// runOnce performs exactly one tick and exits (used by tests and demos).
func runOnce(cmd *cobra.Command, lc loadCfg) {
	results := tick(lc, daemon.Fired{}, nowRFC3339())
	if jsonFlag(cmd) {
		rows := make([]map[string]any, 0, len(results))
		for _, r := range results {
			rows = append(rows, map[string]any{"job": r.job, "status": r.status, "detail": r.detail})
		}
		JSONOut(map[string]any{"jobs": rows})
		return
	}
	fmt.Printf("daemon tick: ran %d job(s)\n", len(results))
	for _, r := range results {
		fmt.Printf("  %s: %s %s\n", r.job, r.status, r.detail)
	}
}

// tickResult records what one scheduled run did.
type tickResult struct {
	job    string
	entry  state.Entry
	status string // ok | failed | skipped
	detail string
}

// tick re-reads the config (so edits apply without restart), computes due
// jobs, runs them respecting [defaults].concurrency, and rewrites the
// heartbeat file. fired accumulates fired job/minute keys across the
// daemon's lifetime; startedAt is the daemon start timestamp.
func tick(lc loadCfg, fired daemon.Fired, startedAt string) []tickResult {
	s := lc.state()
	sd := s.Dir

	cfg, err := configReload(lc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon: config reload failed: %v\n", err)
		return nil
	}

	var mu sync.Mutex
	running := []string{}
	hb := daemon.Heartbeat{PID: os.Getpid(), StartedAt: startedAt, LastTick: nowRFC3339()}
	writeHB := func() {
		mu.Lock()
		hb.Running = append([]string(nil), running...)
		sortStrings(hb.Running)
		daemon.WriteHeartbeat(sd, hb)
		mu.Unlock()
	}
	writeHB()

	// Skip markers are state (never config). Load them before Due so this
	// tick sees markers armed by the GUI while the daemon was idle.
	markers, err := s.LoadSkipNext()
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon: load skip-next markers: %v\n", err)
	}
	skip := make(map[string]bool, len(markers))
	for name := range markers {
		skip[name] = true
	}

	now := time.Now()
	due, skipped := daemon.FilterSkipped(
		daemon.Due(cfg, lastRuns(sd), fired, now), skip, fired, daemon.MinuteKey, now,
	)
	if len(skipped) > 0 {
		consumed := s.ConsumeSkipNext(skipped)
		for _, name := range consumed {
			fmt.Fprintf(os.Stderr, "daemon: skipped next scheduled run for %s\n", name)
		}
		if len(consumed) != len(skipped) {
			fmt.Fprintf(os.Stderr, "daemon: could not consume %d skip-next marker(s)\n", len(skipped)-len(consumed))
		}
	}
	if len(due) == 0 {
		return nil
	}

	limiter := make(chan struct{}, concurrency(cfg))
	done := make(chan tickResult, len(due))
	for _, j := range due {
		j := j
		fired[daemon.MinuteKey(j.Name, now)] = true
		go func() {
			limiter <- struct{}{}
			defer func() { <-limiter }()
			mu.Lock()
			running = append(running, j.Name)
			mu.Unlock()
			writeHB()
			res := scheduledRun(lc, j)
			mu.Lock()
			for i, n := range running {
				if n == j.Name {
					running = append(running[:i], running[i+1:]...)
					break
				}
			}
			mu.Unlock()
			writeHB()
			done <- res
		}()
	}
	var results []tickResult
	for i := 0; i < len(due); i++ {
		results = append(results, <-done)
	}
	sortStringsBy(results, func(i, k int) bool { return results[i].job < results[k].job })
	return results
}

// scheduledRun runs one due job with trigger="schedule"; a lock-busy
// collision (e.g. a manual `haul run` in flight) is skipped cleanly.
func scheduledRun(lc loadCfg, j config.Job) tickResult {
	entry, err := runJobReal(lc, j, "schedule")
	if err != nil {
		var pre *preRunError
		if errors.As(err, &pre) {
			if pre.code == ExitLockBusy {
				return tickResult{job: j.Name, status: "skipped", detail: "lock busy (manual run in flight?)"}
			}
			// record the pre-run failure so it shows up in history
			e := state.Entry{
				TS: nowRFC3339(), Job: j.Name, Engine: j.Engine,
				Status: "failed", Error: pre.msg, Trigger: "schedule",
			}
			lc.state().Append(e)
			return tickResult{job: j.Name, entry: e, status: "failed", detail: pre.msg}
		}
		return tickResult{job: j.Name, status: "failed", detail: err.Error()}
	}
	if entry.Status != "ok" {
		return tickResult{job: j.Name, entry: *entry, status: "failed", detail: entry.Error}
	}
	return tickResult{job: j.Name, entry: *entry, status: "ok"}
}

// runLoop is the foreground daemon: single instance via flock on
// state/daemon.lock, 30s ticks, config reload per tick, clean stop on
// SIGINT/SIGTERM.
func runLoop(lc loadCfg) {
	sd := lc.state().Dir
	lock, err := daemon.Acquire(sd)
	if err != nil {
		Failf(ExitLockBusy, "daemon: %v", err)
	}
	defer lock.Release()

	startedAt := nowRFC3339()
	fmt.Printf("haul daemon started (pid %d, ticks every %s)\n", os.Getpid(), tickInterval)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)

	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	fired := daemon.Fired{}
	report := func(rs []tickResult) {
		for _, r := range rs {
			fmt.Printf("  %s: %s %s\n", r.job, r.status, r.detail)
		}
	}

	// run an initial tick immediately so pending schedules fire at once
	report(tick(lc, fired, startedAt))

	for {
		select {
		case s := <-sig:
			fmt.Printf("haul daemon: %v, stopping cleanly\n", s)
			return
		case <-ticker.C:
			fmt.Printf("haul daemon tick %s\n", time.Now().Format("15:04:05"))
			report(tick(lc, fired, startedAt))
		}
	}
}

var daemonStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show whether the daemon is running (heartbeat + pid check)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		sd := lc.state().Dir
		st := daemon.ReadStatus(sd, time.Now())
		if jsonFlag(cmd) {
			JSONOut(st)
			return
		}
		if !st.Running {
			fmt.Println("daemon: not running")
			return
		}
		fmt.Printf("daemon: running (pid %d, started %s, last tick %s)\n", st.PID, st.StartedAt, st.LastTick)
		if len(st.Jobs) > 0 {
			fmt.Println("running jobs:", st.Jobs)
		}
	},
}

// configReload re-reads the config file from disk.
func configReload(lc loadCfg) (*config.Config, error) {
	cfg, err := config.Load(lc.path)
	if err != nil {
		return nil, err
	}
	cfg.Normalize()
	return cfg, nil
}

// lastRuns maps job → most recent history entry (empty map on error).
func lastRuns(sd string) map[string]state.Entry {
	s, err := state.New(sd)
	if err != nil {
		return map[string]state.Entry{}
	}
	m, err := s.LastByJob()
	if err != nil {
		return map[string]state.Entry{}
	}
	return m
}

// concurrency resolves [defaults].concurrency (≤0 → 1).
func concurrency(cfg *config.Config) int {
	if cfg.Defaults.Concurrency < 1 {
		return 1
	}
	return cfg.Defaults.Concurrency
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for k := i; k > 0 && s[k] < s[k-1]; k-- {
			s[k], s[k-1] = s[k-1], s[k]
		}
	}
}

func sortStringsBy(s []tickResult, less func(i, k int) bool) {
	for i := 1; i < len(s); i++ {
		for k := i; k > 0 && less(k, k-1); k-- {
			s[k], s[k-1] = s[k-1], s[k]
		}
	}
}

func init() {
	daemonCmd.Flags().Bool("once", false, "run one tick and exit (tests/demos)")
	daemonCmd.Flags().Bool("json", false, "machine output (with --once)")
	daemonStatusCmd.Flags().Bool("json", false, "machine output")
	daemonCmd.AddCommand(daemonStatusCmd)
}
