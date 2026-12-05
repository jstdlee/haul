package main

import (
	"os"
	"path/filepath"
)

func main() {
	// Multi-personality binary: invoked as `haul-daemon`, the daemon starts
	// directly (for `ExecStart=/usr/local/bin/haul-daemon` in a systemd unit).
	if filepath.Base(os.Args[0]) == "haul-daemon" {
		os.Args = append([]string{"haul", "daemon"}, os.Args[1:]...)
	}
	Execute()
}
