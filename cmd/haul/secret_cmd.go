package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"haul/internal/config"
	"haul/internal/vault"
)

var secretCmd = &cobra.Command{
	Use:   "secret",
	Short: "Manage vault secrets (set, list, del)",
}

var secretSetCmd = &cobra.Command{
	Use:   "set <name>",
	Short: "Store a secret (value on stdin, no echo, never logged)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		name := args[0]
		lc := mustLoadConfig()
		path := config.VaultPath(lc.cfg, lc.path)
		m, err := vault.Load(path)
		if err != nil {
			Failf(ExitVault, "%v", err)
		}
		val, err := readSecret(os.Stdin)
		if err != nil {
			Failf(ExitUsage, "read secret: %v", err)
		}
		if val == "" {
			Failf(ExitUsage, "empty secret value")
		}
		m[name] = val
		if err := vault.Save(path, m); err != nil {
			Failf(ExitVault, "%v", err)
		}
		fmt.Printf("set secret %q (%d entries in vault)\n", name, len(m))
	},
}

var secretListCmd = &cobra.Command{
	Use:   "list",
	Short: "List secret names (values are never printed)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		m, err := vault.Load(config.VaultPath(lc.cfg, lc.path))
		if err != nil {
			Failf(ExitVault, "%v", err)
		}
		names := vault.Names(m)
		if jsonFlag(cmd) {
			if names == nil {
				names = []string{}
			}
			JSONOut(names)
			return
		}
		for _, n := range names {
			fmt.Println(n)
		}
	},
}

var secretDelCmd = &cobra.Command{
	Use:   "del <name>",
	Short: "Delete a secret",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		path := config.VaultPath(lc.cfg, lc.path)
		m, err := vault.Load(path)
		if err != nil {
			Failf(ExitVault, "%v", err)
		}
		if _, ok := m[args[0]]; !ok {
			Failf(ExitUsage, "no secret named %q", args[0])
		}
		delete(m, args[0])
		if err := vault.Save(path, m); err != nil {
			Failf(ExitVault, "%v", err)
		}
		fmt.Printf("deleted secret %q (%d entries remain)\n", args[0], len(m))
	},
}

// readSecret reads the secret value: no echo on a TTY (term.ReadPassword),
// piped stdin reads everything and trims one trailing newline.
func readSecret(r io.Reader) (string, error) {
	if f, ok := r.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		b, err := term.ReadPassword(int(f.Fd()))
		if err != nil {
			return "", err
		}
		fmt.Fprintln(os.Stderr) // newline after the hidden input
		return string(b), nil
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}

func init() {
	secretListCmd.Flags().Bool("json", false, "machine output")
	secretCmd.AddCommand(secretSetCmd, secretListCmd, secretDelCmd)
}
