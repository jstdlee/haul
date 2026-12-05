package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"haul/internal/config"
	"haul/internal/cron"
	"haul/internal/state"
)

var jobsCmd = &cobra.Command{
	Use:   "jobs",
	Short: "Manage backup jobs (list, get, add, set, del, pause, resume, skip-next)",
}

// jobView is the machine-readable job row.
type jobView struct {
	Name           string        `json:"name"`
	Engine         string        `json:"engine"`
	Source         config.Source `json:"source"`
	Dest           config.Dest   `json:"dest"`
	Cron           string        `json:"cron"`
	Paused         bool          `json:"paused"`
	Excludes       []string      `json:"excludes,omitempty"`
	Keep           config.Keep   `json:"keep,omitempty"`
	RsyncOpts      []string      `json:"rsync_opts,omitempty"`
	ZipPasswordRef string        `json:"zip_password_ref,omitempty"`
	LastStatus     string        `json:"last_status"`
	LastTS         string        `json:"last_ts"`
	NextInMin      int           `json:"next_in_min"` // -1 when paused or unparseable
	SkipNext       bool          `json:"skip_next"`   // one-shot marker armed in state/skip-next.json
}

func viewOf(j config.Job, last *statusCache) jobView {
	v := jobView{
		Name:           j.Name,
		Engine:         j.Engine,
		Source:         j.Source,
		Dest:           j.Dest,
		Cron:           j.Cron,
		Paused:         j.Paused,
		Excludes:       j.Excludes,
		Keep:           j.Keep,
		RsyncOpts:      j.RsyncOpts,
		ZipPasswordRef: j.ZipPasswordRef,
		NextInMin:      -1,
	}
	if last != nil {
		_, v.SkipNext = last.skip[j.Name]
		if e, ok := last.m[j.Name]; ok {
			v.LastStatus = e.Status
			v.LastTS = e.TS
		}
	}
	if !j.Paused {
		if s, err := cron.Parse(j.Cron); err == nil {
			if next := s.Next(time.Now()); !next.IsZero() {
				v.NextInMin = int(time.Until(next).Minutes() + 0.5)
			}
		}
	}
	return v
}

type statusCache struct {
	m    map[string]state.Entry
	skip map[string]string
}

var jobsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List jobs with last status and next fire time",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		cache := loadStatus(lc)
		rows := make([]jobView, 0, len(lc.cfg.Job))
		for _, j := range lc.cfg.Job {
			rows = append(rows, viewOf(j, cache))
		}
		if jsonFlag(cmd) {
			JSONOut(rows)
			return
		}
		for _, r := range rows {
			next := "paused"
			if r.NextInMin >= 0 {
				next = fmt.Sprintf("in %dm", r.NextInMin)
			}
			if r.SkipNext {
				next += " (skip next)"
			}
			fmt.Printf("%-12s %-6s %-10s %-14s %s\n", r.Name, r.Engine, r.Cron, r.LastStatus, next)
		}
	},
}

func loadStatus(lc loadCfg) *statusCache {
	s := lc.state()
	lasts, err := s.LastByJob()
	if err != nil {
		lasts = map[string]state.Entry{}
	}
	skip, err := s.LoadSkipNext()
	if err != nil {
		fmt.Fprintf(os.Stderr, "jobs: load skip-next markers: %v\n", err)
		skip = map[string]string{}
	}
	return &statusCache{m: lasts, skip: skip}
}

var jobsGetCmd = &cobra.Command{
	Use:   "get <name>",
	Short: "Show one job",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		j := lc.cfg.JobByName(args[0])
		if j == nil {
			Failf(ExitUsage, "no job named %q", args[0])
		}
		cache := loadStatus(lc)
		if jsonFlag(cmd) {
			JSONOut(viewOf(*j, cache))
			return
		}
		fmt.Printf("name: %s\nengine: %s\nsource: %s\ndest: %s\ncron: %s\npaused: %v\n",
			j.Name, j.Engine, j.Source, destStr(j.Dest), j.Cron, j.Paused)
		if cache.skip[j.Name] != "" {
			fmt.Println("skip_next: true")
		}
		if len(j.Excludes) > 0 {
			fmt.Println("excludes:", strings.Join(j.Excludes, ", "))
		}
		if j.Keep.Daily > 0 || j.Keep.Weekly > 0 || j.Keep.Monthly > 0 {
			fmt.Printf("keep: daily=%d weekly=%d monthly=%d\n", j.Keep.Daily, j.Keep.Weekly, j.Keep.Monthly)
		}
		if len(j.RsyncOpts) > 0 {
			fmt.Println("rsync_opts:", strings.Join(j.RsyncOpts, " "))
		}
		if j.ZipPasswordRef != "" {
			fmt.Println("zip_password_ref:", j.ZipPasswordRef)
		}
	},
}

func destStr(d config.Dest) string {
	if d.Kind == "ssh" {
		return fmt.Sprintf("ssh remote=%s path=%s", d.Remote, d.Path)
	}
	return fmt.Sprintf("local path=%s", d.Path)
}

// upsertJob validates a candidate job and writes it into the config.
// add: refuses overwrite unless force; set: requires the job to exist
// unless force (then behaves like add).
func upsertJob(lc loadCfg, tomlVal string, mode string, force bool) config.Job {
	j, err := parseJobTOML(tomlVal)
	if err != nil {
		Failf(ExitUsage, "%v", err)
	}
	if j.Name == "" {
		Failf(ExitUsage, "job toml has no name")
	}
	existing := lc.cfg.JobByName(j.Name)
	if mode == "add" && existing != nil && !force {
		Failf(ExitUsage, "job %q already exists (use jobs set to replace, or add --force)", j.Name)
	}
	if mode == "set" && existing == nil && !force {
		Failf(ExitUsage, "no job named %q (use jobs add, or set --force)", j.Name)
	}

	// validate: standalone + against the full config (with this job swapped in)
	merged := *lc.cfg
	found := false
	for i := range merged.Job {
		if merged.Job[i].Name == j.Name {
			merged.Job[i] = j
			found = true
			break
		}
	}
	if !found {
		merged.Job = append(merged.Job, j)
	}
	res := merged.Validate()
	if !res.OK {
		for _, e := range res.Errors {
			fmt.Fprintf(os.Stderr, "error   %s.%s: %s\n", e.Path, e.Field, e.Msg)
		}
		Failf(ExitUsage, "job %q failed validation", j.Name)
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(os.Stderr, "warning %s.%s: %s\n", w.Path, w.Field, w.Msg)
	}
	return j
}

var jobsAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Add a job from --toml (validate first, refuse overwrite)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		t, _ := cmd.Flags().GetString("toml")
		force, _ := cmd.Flags().GetBool("force")
		j := upsertJob(lc, t, "add", force)
		lc.cfg.Job = append(lc.cfg.Job, j)
		saveConfig(lc)
		fmt.Println("added job", j.Name)
	},
}

var jobsSetCmd = &cobra.Command{
	Use:   "set",
	Short: "Replace an existing job from --toml",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		t, _ := cmd.Flags().GetString("toml")
		force, _ := cmd.Flags().GetBool("force")
		j := upsertJob(lc, t, "set", force)
		for i := range lc.cfg.Job {
			if lc.cfg.Job[i].Name == j.Name {
				lc.cfg.Job[i] = j
				break
			}
		}
		saveConfig(lc)
		fmt.Println("set job", j.Name)
	},
}

var jobsDelCmd = &cobra.Command{
	Use:   "del <name>",
	Short: "Delete a job (prints what it did)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		j := lc.cfg.JobByName(args[0])
		if j == nil {
			Failf(ExitUsage, "no job named %q", args[0])
		}
		out := lc.cfg.Job[:0]
		for _, x := range lc.cfg.Job {
			if x.Name != args[0] {
				out = append(out, x)
			}
		}
		lc.cfg.Job = out
		saveConfig(lc)
		fmt.Printf("deleted job %s (engine=%s cron=%q)\n", j.Name, j.Engine, j.Cron)
	},
}

func setPaused(cmd *cobra.Command, name string, paused bool) {
	lc := mustLoadConfig()
	j := lc.cfg.JobByName(name)
	if j == nil {
		Failf(ExitUsage, "no job named %q", name)
	}
	j.Paused = paused
	saveConfig(lc)
	if jsonFlag(cmd) {
		JSONOut(map[string]any{"job": name, "paused": paused})
		return
	}
	if paused {
		fmt.Println("paused", name)
	} else {
		fmt.Println("resumed", name)
	}
}

var jobsPauseCmd = &cobra.Command{
	Use:   "pause <name>",
	Short: "Pause a job",
	Args:  cobra.ExactArgs(1),
	Run:   func(cmd *cobra.Command, args []string) { setPaused(cmd, args[0], true) },
}

var jobsResumeCmd = &cobra.Command{
	Use:   "resume <name>",
	Short: "Resume a paused job",
	Args:  cobra.ExactArgs(1),
	Run:   func(cmd *cobra.Command, args []string) { setPaused(cmd, args[0], false) },
}

// skipNextView is the JSON contract for skip-next set/clear.
type skipNextView struct {
	Job      string `json:"job"`
	SkipNext bool   `json:"skip_next"`
	SetAt    string `json:"set_at"`
}

var jobsSkipNextCmd = &cobra.Command{
	Use:   "skip-next <name>",
	Short: "Skip the next scheduled run of a job once (--clear to cancel)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		name := args[0]
		lc := mustLoadConfig()
		if lc.cfg.JobByName(name) == nil {
			Failf(ExitUsage, "no job named %q", name)
		}
		clear, _ := cmd.Flags().GetBool("clear")
		s := lc.state()
		if clear {
			if err := s.ClearSkipNext(name); err != nil {
				Failf(ExitRuntime, "clear skip-next for %q: %v", name, err)
			}
		} else if err := s.SetSkipNext(name); err != nil {
			Failf(ExitRuntime, "set skip-next for %q: %v", name, err)
		}
		markers, err := s.LoadSkipNext()
		if err != nil {
			Failf(ExitRuntime, "read skip-next markers: %v", err)
		}
		setAt, armed := markers[name]
		if jsonFlag(cmd) {
			JSONOut(skipNextView{Job: name, SkipNext: armed, SetAt: setAt})
			return
		}
		if armed {
			fmt.Printf("%s: skipping next scheduled run (set at %s)\n", name, setAt)
		} else {
			fmt.Printf("%s: next scheduled run no longer skipped\n", name)
		}
	},
}

func saveConfig(lc loadCfg) {
	if err := lc.cfg.Save(lc.path); err != nil {
		Failf(ExitRuntime, "save config: %v", err)
	}
}

func init() {
	jobsAddCmd.Flags().String("toml", "", "job TOML: inline string or @file")
	jobsAddCmd.Flags().Bool("force", false, "overwrite an existing job of the same name")
	jobsSetCmd.Flags().String("toml", "", "job TOML: inline string or @file")
	jobsSetCmd.Flags().Bool("force", false, "create if missing")
	jobsSkipNextCmd.Flags().Bool("clear", false, "cancel an armed skip marker")
	for _, c := range []*cobra.Command{jobsListCmd, jobsGetCmd, jobsPauseCmd, jobsResumeCmd, jobsSkipNextCmd} {
		c.Flags().Bool("json", false, "machine output")
	}
	jobsCmd.AddCommand(jobsListCmd, jobsGetCmd, jobsAddCmd, jobsSetCmd, jobsDelCmd, jobsPauseCmd, jobsResumeCmd, jobsSkipNextCmd)
}
