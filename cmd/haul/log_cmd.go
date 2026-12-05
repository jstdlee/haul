package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"haul/internal/state"
)

var logCmd = &cobra.Command{
	Use:   "log",
	Short: "Show history entries",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		job, _ := cmd.Flags().GetString("job")
		status, _ := cmd.Flags().GetString("status")
		tail, _ := cmd.Flags().GetInt("tail")
		entries, err := lc.state().Query(job, status, tail)
		if err != nil {
			Failf(ExitRuntime, "%v", err)
		}
		if jsonFlag(cmd) {
			if entries == nil {
				entries = []state.Entry{}
			}
			JSONOut(entries)
			return
		}
		if len(entries) == 0 {
			fmt.Println("no history")
			return
		}
		for _, e := range entries {
			mark := "ok  "
			if e.Status != "ok" {
				mark = "FAIL"
			}
			fmt.Printf("%s  %s  %-12s %-6s exit=%-3d %6dms", e.TS, mark, e.Job, e.Engine, e.Exit, e.DurationMS)
			if e.Bytes > 0 {
				fmt.Printf("  %s", humanBytes(e.Bytes))
			}
			if e.Snapshot != "" {
				fmt.Printf("  snap=%s", e.Snapshot)
			}
			if e.Error != "" {
				fmt.Printf("  error=%s", e.Error)
			}
			if e.DryRun {
				fmt.Print("  [dry-run]")
			}
			fmt.Println()
		}
	},
}

var errorsCmd = &cobra.Command{
	Use:   "errors",
	Short: "Show the most recent failed runs (red when on a TTY)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		tail, _ := cmd.Flags().GetInt("tail")
		entries, err := lc.state().Query("", "failed", tail)
		if err != nil {
			Failf(ExitRuntime, "%v", err)
		}
		if jsonFlag(cmd) {
			if entries == nil {
				entries = []state.Entry{}
			}
			JSONOut(entries)
			return
		}
		if len(entries) == 0 {
			fmt.Println("no failed runs")
			return
		}
		for _, e := range entries {
			line := fmt.Sprintf("%s  %s  engine=%s exit=%d  %s", e.TS, e.Job, e.Engine, e.Exit, e.Error)
			fmt.Println(colorIfTTY("31", line))
		}
	},
}

func init() {
	logCmd.Flags().String("job", "", "filter by job name")
	logCmd.Flags().String("status", "", "filter by status (ok|failed)")
	logCmd.Flags().Int("tail", 20, "show the last N entries")
	logCmd.Flags().Bool("json", false, "machine output")
	errorsCmd.Flags().Int("tail", 20, "show the last N failed entries")
	errorsCmd.Flags().Bool("json", false, "machine output")
}

func humanBytes(b int64) string {
	const k = 1024
	switch {
	case b >= k*k*k:
		return fmt.Sprintf("%.1fGB", float64(b)/(k*k*k))
	case b >= k*k:
		return fmt.Sprintf("%.1fMB", float64(b)/(k*k))
	case b >= k:
		return fmt.Sprintf("%.1fKB", float64(b)/k)
	default:
		return fmt.Sprintf("%dB", b)
	}
}

// colorIfTTY colors the text red only when stdout is a terminal.
func colorIfTTY(code, s string) string {
	if fi, err := os.Stdout.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		return "\033[" + code + "m" + s + "\033[0m"
	}
	return s
}
