package core

import (
	"fmt"
	"os"
	"os/exec"
)

// SpawnDetached starts exe with args as a detached process (DESIGN §10): a new
// session on Linux, a detached process without a console window on Windows.
// Its stdio goes to the null device, its working directory is the temp dir
// (so it never keeps the share busy), and it is not waited for.
func SpawnDetached(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = os.TempDir()
	// nil Stdin/Stdout/Stderr make exec connect them to os.DevNull.
	cmd.SysProcAttr = detachedAttr()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot start %s in the background: %w", exe, err)
	}
	return cmd.Process.Release()
}
