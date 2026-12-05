package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"haul/internal/config"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Config file helpers (path, init)",
}

var configPathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the config file path",
	Run: func(cmd *cobra.Command, args []string) {
		p := config.Path()
		if jsonFlag(cmd) {
			JSONOut(map[string]string{"path": p})
			return
		}
		fmt.Println(p)
	},
}

var configInitCmd = &cobra.Command{
	Use:   "init",
	Short: "Write a commented sample config",
	Run: func(cmd *cobra.Command, args []string) {
		p := config.Path()
		force, _ := cmd.Flags().GetBool("force")
		if _, err := os.Stat(p); err == nil && !force {
			Failf(ExitUsage, "config already exists: %s (use --force to overwrite)", p)
		}
		if err := os.MkdirAll(dirOf(p), 0o700); err != nil {
			Failf(ExitRuntime, "create config dir: %v", err)
		}
		if err := os.WriteFile(p, []byte(config.Sample), 0o600); err != nil {
			Failf(ExitRuntime, "write config: %v", err)
		}
		if jsonFlag(cmd) {
			JSONOut(map[string]string{"path": p, "written": "true"})
			return
		}
		fmt.Println("wrote", p)
	},
}

func dirOf(p string) string {
	if i := len(p) - 1; i > 0 {
		for ; i > 0; i-- {
			if p[i] == '/' {
				return p[:i]
			}
		}
	}
	return "."
}

func init() {
	configInitCmd.Flags().Bool("force", false, "overwrite an existing config")
	configPathCmd.Flags().Bool("json", false, "machine output")
	configInitCmd.Flags().Bool("json", false, "machine output")
	configCmd.AddCommand(configPathCmd, configInitCmd)
}
