package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"haul/internal/config"
	"haul/internal/hooks"
)

var hookCmd = &cobra.Command{
	Use:   "hook",
	Short: "Test notification hooks (web / telegram / ntfy)",
}

var hookTestCmd = &cobra.Command{
	Use:   "test [web|telegram|ntfy|all]",
	Short: "Send a synthetic event to the configured hook(s) and report delivery",
	Args:  cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		which := "all"
		if len(args) == 1 {
			which = args[0]
		}
		switch which {
		case "web", "telegram", "ntfy", "all":
		default:
			Failf(ExitUsage, "hook test: unknown channel %q (want web|telegram|ntfy|all)", which)
		}
		h := hooks.Effective(lc.cfg.Hooks, nil)
		if h == nil {
			Failf(ExitUsage, "no hooks configured in [hooks]")
		}

		channels := hooks.Channels(h)
		if which != "all" {
			found := false
			for _, ch := range channels {
				if ch == which {
					found = true
				}
			}
			if !found {
				Failf(ExitUsage, "no %s hook configured in [hooks]", which)
			}
			channels = []string{which}
		}

		ev := hooks.TestEvent()
		res := map[string]string{}
		ok := true
		for _, ch := range channels {
			sub := config.Hooks{}
			switch ch {
			case "web":
				sub.Web = h.Web
			case "telegram":
				sub.Telegram = h.Telegram
			case "ntfy":
				sub.Ntfy = h.Ntfy
			}
			if err := firstErr(hooks.Send(&sub, lc.secretLookup(), ev)); err != nil {
				res[ch] = "err: " + err.Error()
				ok = false
			} else {
				res[ch] = "ok"
			}
		}
		if jsonFlag(cmd) {
			JSONOut(res)
			return
		}
		for _, ch := range hookOrder(res) {
			fmt.Printf("%s: %s\n", ch, res[ch])
		}
		if !ok {
			os.Exit(ExitRuntime)
		}
	},
}

func firstErr(m map[string]error) error {
	for _, e := range m {
		if e != nil {
			return e
		}
	}
	return nil
}

func hookOrder(res map[string]string) []string {
	out := []string{}
	for _, ch := range []string{"web", "telegram", "ntfy"} {
		if _, ok := res[ch]; ok {
			out = append(out, ch)
		}
	}
	return out
}

func init() {
	hookTestCmd.Flags().Bool("json", false, "machine output")
	hookCmd.AddCommand(hookTestCmd)
}
