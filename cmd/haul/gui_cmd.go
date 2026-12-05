package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"

	"haul/gui"
)

// guiDir returns the cache dir where the embedded GUI sources live.
// HAUL_GUI_DIR overrides it (e.g. for development).
func guiDir() string {
	if p := os.Getenv("HAUL_GUI_DIR"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "share", "haul", "gui")
	}
	return filepath.Join(home, ".local", "share", "haul", "gui")
}

var guiCmd = &cobra.Command{
	Use:   "gui",
	Short: "Run the Haul GUI (NSH app; needs the nsh runtime on PATH)",
	Run: func(cmd *cobra.Command, args []string) {
		if d, _ := cmd.Flags().GetString("dir"); d != "" {
			os.Setenv("HAUL_GUI_DIR", d)
		}
		dir := guiDir()
		if err := extractGUI(dir); err != nil {
			Failf(ExitRuntime, "extract GUI: %v", err)
		}
		nsh, err := exec.LookPath("nsh")
		if err != nil {
			Failf(ExitRuntime, `the GUI needs the NSH runtime ("nsh" on PATH).
Install it with:  curl -fsSL https://nsh.dev/install.sh | sh
Then run:         haul gui`)
		}
		fmt.Fprintf(os.Stderr, "starting GUI from %s\n", dir)
		c := exec.Command(nsh, "run", "--window-size", "1200x800", dir)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		c.Env = append(os.Environ(), "HAUL_GUI=1")
		if err := c.Run(); err != nil {
			Failf(ExitRuntime, "nsh run: %v", err)
		}
	},
}

// extractGUI writes the embedded sources into dir if they changed.
func extractGUI(dir string) error {
	emb := gui.FS()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return fsWalk(emb, ".", func(name string, data []byte, mode fs.FileMode) error {
		dst := filepath.Join(dir, filepath.FromSlash(name))
		if cur, err := os.ReadFile(dst); err == nil && string(cur) == string(data) {
			return nil // unchanged
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
}

func fsWalk(fsys fs.FS, root string, fn func(name string, data []byte, mode fs.FileMode) error) error {
	return fs.WalkDir(fsys, root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		return fn(p, data, d.Type().Perm())
	})
}

func init() {
	guiCmd.Flags().String("dir", "", "override the GUI cache directory (or HAUL_GUI_DIR)")
}
