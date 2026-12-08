// Package version exposes the build-time version string for Libro.
package version

import (
	"os"
	"strings"
)

// Version is set at build time via -ldflags "-X libro/internal/version.Version=X.X.X"
var Version = "dev"

// Holder fingerprints the code the holder process runs (terminals, agent
// integration, the holder itself); make sets it. A reload cannot load a change
// to it, so a different value asks for a full restart. Empty means unknown.
var Holder = ""

func init() {
	if Version != "dev" {
		return
	}
	if b, err := os.ReadFile("VERSION"); err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			Version = v
		}
	}
}
