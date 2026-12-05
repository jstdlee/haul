package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"haul/internal/config"
	"haul/internal/vault"
)

func init() {
	validateCmd.Flags().Bool("json", false, "machine output")
}

var validateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Validate the haul config",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		res := lc.cfg.Validate()
		res = withVaultChecks(lc, res)
		if jsonFlag(cmd) {
			JSONOut(res)
		}
		if !res.OK {
			for _, e := range res.Errors {
				fmt.Fprintf(os.Stderr, "error   %s.%s: %s\n", e.Path, e.Field, e.Msg)
			}
			os.Exit(ExitUsage)
		}
		for _, w := range res.Warnings {
			fmt.Fprintf(os.Stderr, "warning %s.%s: %s\n", w.Path, w.Field, w.Msg)
		}
		if !jsonFlag(cmd) {
			fmt.Println("config ok")
		}
	},
}

// withVaultChecks adds vault-reference validation to the structural result.
// Only possible when the vault is openable (HAUL_VAULT_PASS set); otherwise
// a warning is emitted instead of a hard error.
func withVaultChecks(lc loadCfg, res config.Result) config.Result {
	refs := lc.cfg.SecretNames()
	if len(refs) == 0 {
		return res
	}
	path := config.VaultPath(lc.cfg, lc.path)
	m, err := vault.Load(path)
	if err != nil {
		if _, unavailable := err.(*vault.UnavailableError); unavailable {
			res.Warnings = append(res.Warnings, config.Problem{
				Path: "vault", Field: "path",
				Msg: "cannot verify secret references: " + err.Error(),
			})
			return res
		}
	}
	for _, name := range refs {
		if _, ok := m[name]; !ok {
			res.OK = false
			res.Errors = append(res.Errors, config.Problem{
				Path: "vault", Field: name,
				Msg: fmt.Sprintf("config references missing secret %q", name),
			})
		}
	}
	return res
}
