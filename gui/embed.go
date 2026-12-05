// Package gui carries the NSH TSX sources for Haul's GUI client. They are
// embedded into the haul binary; `haul gui` extracts them to a cache dir and
// runs them with the NSH runtime.
package gui

import (
	"embed"
	"io/fs"
)

//go:embed App.tsx nsh.json tsconfig.json
var assets embed.FS

// FS returns the embedded GUI sources.
func FS() fs.FS { return assets }
