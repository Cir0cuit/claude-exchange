//go:build !windows

package install

import (
	"os"
	"os/exec"
	"syscall"
)

// runInstead replaces this process with program; it returns only when that
// does not start.
func runInstead(program string, args []string) (int, bool) {
	_ = syscall.Exec(program, append([]string{program}, args...), os.Environ())
	return 0, false
}

// hideWindow is for Windows only.
func hideWindow(*exec.Cmd) {}
