//go:build !windows

package core

import (
	"errors"
	"os"
	"syscall"
)

// processAlive reports whether pid exists. EPERM means it exists but belongs
// to someone else.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Elevated reports whether this process may do more than the user's other
// programs: it runs as root.
func Elevated() bool { return os.Geteuid() == 0 }
