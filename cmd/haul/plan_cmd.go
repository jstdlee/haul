package main

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"haul/internal/cron"
)

var planN int
var planAll bool

var planCmd = &cobra.Command{
	Use:   "plan <job> | plan --all",
	Short: "Show the next N fire times (RFC3339)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		type row struct {
			Job  string   `json:"job"`
			Next []string `json:"next"`
		}
		var rows []row

		collect := func(name, expr string) {
			s, err := cron.Parse(expr)
			if err != nil {
				Failf(ExitUsage, "job %q: %v", name, err)
			}
			times := s.NextN(time.Now(), planN)
			var out []string
			for _, t := range times {
				out = append(out, t.Format(time.RFC3339))
			}
			rows = append(rows, row{Job: name, Next: out})
		}

		if planAll {
			for _, j := range lc.cfg.Job {
				collect(j.Name, j.Cron)
			}
		} else {
			if len(args) != 1 {
				Failf(ExitUsage, "plan requires one job name (or --all)")
			}
			j := lc.cfg.JobByName(args[0])
			if j == nil {
				Failf(ExitUsage, "no job named %q", args[0])
			}
			collect(j.Name, j.Cron)
		}

		if jsonFlag(cmd) {
			JSONOut(rows)
			return
		}
		for _, r := range rows {
			fmt.Println(r.Job + ":")
			for _, t := range r.Next {
				fmt.Println("  " + t)
			}
		}
	},
}

func init() {
	planCmd.Flags().IntVarP(&planN, "num", "n", 5, "number of upcoming fire times")
	planCmd.Flags().BoolVar(&planAll, "all", false, "plan every job")
	planCmd.Flags().Bool("json", false, "machine output")
}
