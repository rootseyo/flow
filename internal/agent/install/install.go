// Package install holds the scripts that install the agent as a service.
package install

import "embed"

// Scripts contains install.sh (Linux and macOS) and install.ps1 (Windows).
//
//go:embed install.sh install.ps1
var Scripts embed.FS
