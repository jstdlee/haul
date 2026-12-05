package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/BurntSushi/toml"

	"haul/internal/config"
	"haul/internal/probe"
)

var remotesCmd = &cobra.Command{
	Use:   "remotes",
	Short: "List ssh destination hosts (add/del/check: see usage)",
}

var remotesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List configured remotes",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		if jsonFlag(cmd) {
			JSONOut(lc.cfg.Remote)
			return
		}
		for _, r := range lc.cfg.Remote {
			key := ""
			if r.Key != "" {
				key = " key=" + r.Key
			}
			fmt.Printf("%-10s %s@%s:%d%s\n", r.Name, r.User, r.Host, r.Port, key)
		}
	},
}

var remotesAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Add a remote from --toml (refuses overwrite unless --force)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		t, _ := cmd.Flags().GetString("toml")
		force, _ := cmd.Flags().GetBool("force")
		r, err := parseRemoteTOML(t)
		if err != nil {
			Failf(ExitUsage, "%v", err)
		}
		if lc.cfg.RemoteByName(r.Name) != nil && !force {
			Failf(ExitUsage, "remote %q already exists (use --force)", r.Name)
		}
		if existing := lc.cfg.RemoteByName(r.Name); existing != nil {
			*existing = r
		} else {
			lc.cfg.Remote = append(lc.cfg.Remote, r)
		}
		saveConfig(lc)
		fmt.Println("added remote", r.Name)
	},
}

var remotesDelCmd = &cobra.Command{
	Use:   "del <name>",
	Short: "Delete a remote (fails if a job still references it)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		r := lc.cfg.RemoteByName(args[0])
		if r == nil {
			Failf(ExitUsage, "no remote named %q", args[0])
		}
		for _, j := range lc.cfg.Job {
			if j.Dest.Kind == "ssh" && j.Dest.Remote == args[0] {
				Failf(ExitUsage, "remote %q is still referenced by job %q", args[0], j.Name)
			}
		}
		out := lc.cfg.Remote[:0]
		for _, x := range lc.cfg.Remote {
			if x.Name != args[0] {
				out = append(out, x)
			}
		}
		lc.cfg.Remote = out
		saveConfig(lc)
		fmt.Printf("deleted remote %s (%s@%s:%d)\n", r.Name, r.User, r.Host, r.Port)
	},
}

func parseRemoteTOML(v string) (config.Remote, error) {
	data := v
	if strings.HasPrefix(v, "@") {
		b, err := os.ReadFile(strings.TrimPrefix(v, "@"))
		if err != nil {
			return config.Remote{}, fmt.Errorf("read --toml file: %w", err)
		}
		data = string(b)
	}
	var r config.Remote
	if err := toml.Unmarshal([]byte(data), &r); err != nil {
		return config.Remote{}, fmt.Errorf("parse remote toml: %w", err)
	}
	if r.Name == "" {
		return config.Remote{}, fmt.Errorf("remote toml has no name")
	}
	return r, nil
}

var remotesCheckCmd = &cobra.Command{
	Use:   "check <name>",
	Short: "Probe a remote: ping (+TCP fallback), ssh banner, sftp, smb negotiate, rsync greeting",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		r := lc.cfg.RemoteByName(args[0])
		if r == nil {
			Failf(ExitUsage, "no remote named %q", args[0])
		}
		c := probe.CheckRemote(probeSpec(*r), 3*time.Second)
		if jsonFlag(cmd) {
			JSONOut(c)
		} else {
			printCheck(c)
		}
		// exit 0 when at least one layer reached the host, 2 otherwise
		if !c.Reachable() {
			os.Exit(ExitRuntime)
		}
	},
}

// printCheck renders the layered result for humans.
func printCheck(c probe.Check) {
	fmt.Printf("remote %s\n", c.Remote)
	icmp := "fail"
	if c.ICMP.Status == "ok" {
		icmp = fmt.Sprintf("ok (%.1fms)", c.ICMP.RTTMS)
	}
	fmt.Printf("  icmp:      %s via %s\n", icmp, c.ICMP.Method)
	if c.ICMP.Error != "" {
		fmt.Printf("             icmp: %s\n", c.ICMP.Error)
	}
	mark := func(ok bool) string {
		if ok {
			return "ok"
		}
		return "unreachable"
	}
	fmt.Printf("  tcp ssh:   %s\n", mark(c.TCP["ssh"]))
	fmt.Printf("  tcp rsync: %s\n", mark(c.TCP["rsync"]))
	fmt.Printf("  tcp smb:   %s\n", mark(c.TCP["smb"]))
	banner := c.SSHBanner
	if banner == "" {
		banner = "-"
	}
	fmt.Printf("  ssh banner: %s\n", banner)
	fmt.Printf("  sftp:      %s", c.SFTP.Status)
	if c.SFTP.Reason != "" {
		fmt.Printf(" (%s)", c.SFTP.Reason)
	}
	fmt.Println()
	dialect := c.SmbDialect
	if dialect == "" {
		dialect = "-"
	}
	fmt.Printf("  smb dialect: %s\n", dialect)
	for _, e := range c.Errors {
		fmt.Printf("  error: %s\n", e)
	}
}

func init() {
	remotesListCmd.Flags().Bool("json", false, "machine output")
	remotesAddCmd.Flags().String("toml", "", "remote TOML: inline string or @file")
	remotesAddCmd.Flags().Bool("force", false, "overwrite an existing remote of the same name")
	remotesCheckCmd.Flags().Bool("json", false, "machine output")
	remotesCmd.AddCommand(remotesListCmd, remotesAddCmd, remotesDelCmd, remotesCheckCmd)
}
