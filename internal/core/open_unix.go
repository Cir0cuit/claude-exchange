//go:build !windows

package core

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// HasDisplay reports whether this process can show a page to the user: a
// graphical session is running (X11 or Wayland). On macOS there always is
// one.
func HasDisplay() bool {
	if runtime.GOOS == "darwin" {
		return true
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// OpenURL opens url in the user's browser. The opener is started directly,
// never through a shell, as a detached process that is not waited for: the
// browser it starts must outlive this command.
func OpenURL(url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	path, err := exec.LookPath(opener)
	if err != nil {
		return fmt.Errorf("%s is not installed", opener)
	}
	return SpawnDetached(path, url)
}
