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
	"haul/internal/vault"
)

var remotesCmd = &cobra.Command{
	Use:   "remotes",
	Short: "Manage ssh destination hosts (list/get/add/edit/del/check)",
}

var remotesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List configured remotes (password never shown: \"set\" only)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		if jsonFlag(cmd) {
			views := make([]config.RemoteView, 0, len(lc.cfg.Remote))
			for _, r := range lc.cfg.Remote {
				views = append(views, r.View())
			}
			JSONOut(views)
			return
		}
		for _, r := range lc.cfg.Remote {
			key := ""
			if r.Key != "" {
				key = " key=" + r.Key
			}
			pw := ""
			if r.Password != "" {
				pw = " pw=set"
			}
			fmt.Printf("%-10s %s@%s:%d%s auth=%s%s\n", r.Name, r.User, r.Host, r.Port, key, r.EffectiveAuth(), pw)
		}
	},
}

var remotesGetCmd = &cobra.Command{
	Use:   "get <name>",
	Short: "Show one remote (password = \"set\"/\"\", never the secret)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		r := lc.cfg.RemoteByName(args[0])
		if r == nil {
			Failf(ExitUsage, "no remote named %q", args[0])
		}
		if jsonFlag(cmd) {
			JSONOut(r.View())
			return
		}
		fmt.Printf("name: %s\nhost: %s\nport: %d\nuser: %s\nkey: %s\nauth: %s\npassword: %s\n",
			r.Name, r.Host, r.Port, r.User, r.Key, r.EffectiveAuth(), passwordState(r.Password))
	},
}

// passwordState renders a vault password ref for humans.
func passwordState(ref string) string {
	if ref == "" {
		return ""
	}
	return "set (" + ref + ")"
}

var remotesAddCmd = &cobra.Command{
	Use:   "add --name <name> --host <host> [--port N] [--user u] [--key path] [--auth key|password] [--password-stdin]",
	Short: "Add a remote (flags or --toml; --password-stdin stores the secret in the vault)",
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		r, err := remoteFromFlags(cmd)
		if err != nil {
			Failf(ExitUsage, "%v", err)
		}
		if lc.cfg.RemoteByName(r.Name) != nil && !flagBool(cmd, "force") {
			Failf(ExitUsage, "remote %q already exists (use --force)", r.Name)
		}
		if lc.cfg.RemoteByName(r.Name) != nil {
			*lc.cfg.RemoteByName(r.Name) = r
		} else {
			lc.cfg.Remote = append(lc.cfg.Remote, r)
		}
		// vault autostore: the typed password becomes secret remote-<name>
		// and the config only carries the vault ref.
		if flagBool(cmd, "password-stdin") {
			ref, err := storeRemotePassword(cmd, lc, r.Name, "")
			if err != nil {
				Failf(errCode(err), "%v", err)
			}
			lc.cfg.RemoteByName(r.Name).Password = ref
		}
		if err := validateTouchedRemote(lc, r.Name); err != nil {
			Failf(ExitUsage, "%v", err)
		}
		saveConfig(lc)
		fmt.Println("added remote", r.Name)
	},
}

var remotesEditCmd = &cobra.Command{
	Use:   "edit <name> [--host] [--port] [--user] [--key] [--auth] [--new-name] [--password-stdin | --clear-password]",
	Short: "Edit a remote in place (merge flags; rename with --new-name)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		idx := -1
		for i := range lc.cfg.Remote {
			if lc.cfg.Remote[i].Name == args[0] {
				idx = i
			}
		}
		if idx < 0 {
			Failf(ExitUsage, "no remote named %q", args[0])
		}
		r := lc.cfg.Remote[idx]
		changed := false
		if cmd.Flags().Changed("host") {
			r.Host, changed = flagString(cmd, "host"), true
		}
		if cmd.Flags().Changed("port") {
			r.Port, changed = flagInt(cmd, "port"), true
		}
		if cmd.Flags().Changed("user") {
			r.User, changed = flagString(cmd, "user"), true
		}
		if cmd.Flags().Changed("key") {
			r.Key, changed = flagString(cmd, "key"), true
		}
		if cmd.Flags().Changed("auth") {
			r.Auth, changed = flagString(cmd, "auth"), true
		}
		if flagBool(cmd, "clear-password") && r.Password != "" {
			if err := deleteRemotePassword(lc, r.Password); err != nil {
				Failf(errCode(err), "%v", err)
			}
			r.Password = ""
			changed = true
		}
		if flagBool(cmd, "password-stdin") {
			ref, err := storeRemotePassword(cmd, lc, r.Name, r.Password)
			if err != nil {
				Failf(errCode(err), "%v", err)
			}
			r.Password = ref
			changed = true
		}
		oldName := args[0]
		if cmd.Flags().Changed("new-name") {
			nn := flagString(cmd, "new-name")
			if nn == "" {
				Failf(ExitUsage, "--new-name must not be empty")
			}
			if other := lc.cfg.RemoteByName(nn); other != nil && other.Name != oldName {
				Failf(ExitUsage, "remote %q already exists", nn)
			}
			r.Name = nn
			changed = true
		}
		if !changed {
			Failf(ExitUsage, "nothing to change (give at least one flag; see --help)")
		}
		lc.cfg.Remote[idx] = r

		if err := validateTouchedRemote(lc, r.Name); err != nil {
			Failf(ExitUsage, "%v", err)
		}
		saveConfig(lc)
		fmt.Printf("edited remote %s\n", r.Name)

		// rename: jobs keep referencing the old name → next validate errors.
		// Warnings go to stderr so the GUI can toast them.
		if r.Name != oldName {
			for _, j := range lc.cfg.Job {
				if j.Dest.Kind == "ssh" && j.Dest.Remote == oldName {
					fmt.Fprintf(os.Stderr, "warning: job %q still references remote %q (dest) — run `haul validate`\n", j.Name, oldName)
				}
				if j.Source.IsRemote() && j.Source.Remote == oldName {
					fmt.Fprintf(os.Stderr, "warning: job %q still references remote %q (source) — run `haul validate`\n", j.Name, oldName)
				}
			}
		}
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
			if j.Source.IsRemote() && j.Source.Remote == args[0] {
				Failf(ExitUsage, "remote %q is still referenced by job %q (source)", args[0], j.Name)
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

// remoteFromFlags builds a remote from --toml (inline string or @file)
// or from the --name/--host/--port/--user/--key/--auth flags.
func remoteFromFlags(cmd *cobra.Command) (config.Remote, error) {
	if t := flagString(cmd, "toml"); t != "" {
		return parseRemoteTOML(t)
	}
	name := flagString(cmd, "name")
	if name == "" || flagString(cmd, "host") == "" {
		return config.Remote{}, fmt.Errorf("remote needs --name and --host (or --toml)")
	}
	r := config.Remote{
		Name: name,
		Host: flagString(cmd, "host"),
		Port: flagInt(cmd, "port"),
		User: flagString(cmd, "user"),
		Key:  flagString(cmd, "key"),
		Auth: flagString(cmd, "auth"),
	}
	return r, nil
}

// storeRemotePassword reads the password from stdin and stores it in the
// vault under secretName (or the existing ref's name when one is set).
// Returns the vault ref to store in the config.
func storeRemotePassword(cmd *cobra.Command, lc loadCfg, remoteName, existingRef string) (string, error) {
	path := config.VaultPath(lc.cfg, lc.path)
	m, err := vault.Load(path)
	if err != nil {
		return "", &vaultUnavailable{err}
	}
	val, err := readSecret(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	if val == "" {
		return "", fmt.Errorf("empty password value")
	}
	secretName := "remote-" + remoteName
	if strings.HasPrefix(existingRef, "vault:") {
		secretName = strings.TrimPrefix(existingRef, "vault:")
	}
	m[secretName] = val
	if err := vault.Save(path, m); err != nil {
		return "", &vaultUnavailable{err}
	}
	return "vault:" + secretName, nil
}

// deleteRemotePassword removes the secret behind a vault ref.
func deleteRemotePassword(lc loadCfg, ref string) error {
	if !strings.HasPrefix(ref, "vault:") {
		return nil
	}
	path := config.VaultPath(lc.cfg, lc.path)
	m, err := vault.Load(path)
	if err != nil {
		return &vaultUnavailable{err}
	}
	delete(m, strings.TrimPrefix(ref, "vault:"))
	if err := vault.Save(path, m); err != nil {
		return &vaultUnavailable{err}
	}
	return nil
}

// vaultUnavailable marks vault failures (exit code 4).
type vaultUnavailable struct{ err error }

func (e *vaultUnavailable) Error() string { return e.err.Error() }

func errCode(err error) int {
	if _, ok := err.(*vaultUnavailable); ok {
		return ExitVault
	}
	return ExitUsage
}

// validateTouchedRemote runs full-config validation and fails when the
// named remote itself has problems (unrelated config problems are not
// this command's business).
func validateTouchedRemote(lc loadCfg, name string) error {
	base := lc.cfg.RemotePath(name)
	if base == "" {
		return fmt.Errorf("remote %q missing after edit", name)
	}
	res := lc.cfg.Validate()
	var msgs []string
	for _, e := range res.Errors {
		if e.Path == base {
			msgs = append(msgs, fmt.Sprintf("%s.%s: %s", e.Path, e.Field, e.Msg))
		}
	}
	if len(msgs) > 0 {
		return fmt.Errorf("remote %q failed validation: %s", name, strings.Join(msgs, "; "))
	}
	return nil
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
	Short: "Probe a remote: reachability layers, then authenticated ssh/sftp/smb probes",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		lc := mustLoadConfig()
		r := lc.cfg.RemoteByName(args[0])
		if r == nil {
			Failf(ExitUsage, "no remote named %q", args[0])
		}
		spec := probeSpec(*r)
		// password material: resolved here (the probe package never opens
		// the vault); an unreadable vault leaves it empty → probes report
		// "untested" with a reason instead of failing hard.
		if r.Password != "" {
			if m, err := vault.Load(config.VaultPath(lc.cfg, lc.path)); err == nil {
				spec.Password = m[strings.TrimPrefix(r.Password, "vault:")]
			}
		}
		c := probe.CheckRemote(spec, 3*time.Second)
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
	fmt.Printf("  ssh auth:  %s", c.SSHAuth.Status)
	if c.SSHAuth.Detail != "" {
		fmt.Printf(" (%s)", c.SSHAuth.Detail)
	}
	if c.SSHAuth.Reason != "" {
		fmt.Printf(" [%s]", c.SSHAuth.Reason)
	}
	fmt.Println()
	fmt.Printf("  sftp:      %s", c.SFTP.Status)
	if c.SFTP.Reason != "" {
		fmt.Printf(" (%s)", c.SFTP.Reason)
	}
	fmt.Println()
	fmt.Printf("  smb:       %s", c.SMB.Status)
	if c.SMB.Detail != "" {
		fmt.Printf(" (%s)", c.SMB.Detail)
	}
	if c.SMB.Reason != "" {
		fmt.Printf(" [%s]", c.SMB.Reason)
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

// small flag helpers (GetString/GetBool/GetInt with defaults)
func flagString(cmd *cobra.Command, name string) string {
	v, _ := cmd.Flags().GetString(name)
	return v
}

func flagBool(cmd *cobra.Command, name string) bool {
	v, _ := cmd.Flags().GetBool(name)
	return v
}

func flagInt(cmd *cobra.Command, name string) int {
	v, _ := cmd.Flags().GetInt(name)
	return v
}

func init() {
	remotesListCmd.Flags().Bool("json", false, "machine output")
	remotesGetCmd.Flags().Bool("json", false, "machine output")
	remotesAddCmd.Flags().String("toml", "", "remote TOML: inline string or @file (legacy M2 form)")
	remotesAddCmd.Flags().Bool("force", false, "overwrite an existing remote of the same name")
	remotesAddCmd.Flags().String("name", "", "remote name")
	remotesAddCmd.Flags().String("host", "", "host name or IP")
	remotesAddCmd.Flags().Int("port", 22, "ssh port")
	remotesAddCmd.Flags().String("user", "", "ssh user")
	remotesAddCmd.Flags().String("key", "", "path to ssh private key (key auth)")
	remotesAddCmd.Flags().String("auth", "", "auth mode: key | password (default: key if key set else password)")
	remotesAddCmd.Flags().Bool("password-stdin", false, "read the password from stdin and store it in the vault as remote-<name>")
	remotesEditCmd.Flags().String("host", "", "new host")
	remotesEditCmd.Flags().Int("port", 22, "new ssh port")
	remotesEditCmd.Flags().String("user", "", "new ssh user")
	remotesEditCmd.Flags().String("key", "", "new key path (\"\" clears the key)")
	remotesEditCmd.Flags().String("auth", "", "new auth mode: key | password")
	remotesEditCmd.Flags().String("new-name", "", "rename the remote")
	remotesEditCmd.Flags().Bool("password-stdin", false, "read a new password from stdin (overwrites the vault secret)")
	remotesEditCmd.Flags().Bool("clear-password", false, "delete the stored password secret and drop the ref")
	remotesEditCmd.Flags().Bool("json", false, "machine output")
	remotesCheckCmd.Flags().Bool("json", false, "machine output")
	remotesCmd.AddCommand(remotesListCmd, remotesGetCmd, remotesAddCmd, remotesEditCmd, remotesDelCmd, remotesCheckCmd)
}
