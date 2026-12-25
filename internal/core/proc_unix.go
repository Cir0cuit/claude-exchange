//go:build !windows

package core

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

// processAlive reports whether pid exists. EPERM means it exists but belongs
// to someone else.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// runningSystem names the system that runs here since its last start, and the
// processes that this one can see: a container has the boot id of its host and
// process numbers of its own. "" when that cannot be told.
func runningSystem() string {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	id := strings.TrimSpace(string(boot))
	pids, perr := os.Readlink("/proc/self/ns/pid")
	if err != nil || perr != nil || id == "" || pids == "" {
		return ""
	}
	return HashString(id + " " + pids)
}

// Elevated reports whether this process may do more than the user's other
// programs: it runs as root.
func Elevated() bool { return os.Geteuid() == 0 }
