//go:build windows

package core

import (
	"os"
	"path/filepath"
)

// HasDisplay reports whether this process can show a page to the user. A
// Windows session always has a desktop.
func HasDisplay() bool {
	return true
}

// OpenURL opens url in the user's browser. The opener is started directly,
// never through a shell (cmd would read "&" in the address as a command
// separator), as a detached process that is not waited for.
func OpenURL(url string) error {
	rundll := "rundll32.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		rundll = filepath.Join(root, "System32", "rundll32.exe")
	}
	return SpawnDetached(rundll, "url.dll,FileProtocolHandler", url)
}
