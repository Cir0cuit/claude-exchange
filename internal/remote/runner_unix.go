//go:build !windows

package remote

import (
	"os/exec"
	"syscall"
	"time"
)

func lookProgram(name string) (string, error) { return exec.LookPath(name) }

func run(cmd *exec.Cmd) error { return cmd.Run() }

// prepare puts the program into a process group of its own and stops the
// whole group, because rsync and scp start an ssh of their own.
func prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	endWithParent(cmd.SysProcAttr)
	cmd.Cancel = func() error {
		pid := cmd.Process.Pid
		err := syscall.Kill(-pid, syscall.SIGTERM)
		// Whatever ignores that is killed; the group is gone when all of
		// its processes are.
		time.AfterFunc(killWait-time.Second, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
		return err
	}
}
