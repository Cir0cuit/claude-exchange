//go:build windows

package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

const createNoWindow = 0x08000000

// lookProgram prefers the OpenSSH that comes with Windows: another one on
// PATH (Git, Cygwin) does not understand paths such as C:\Users.
func lookProgram(name string) (string, error) {
	if name == "ssh" || name == "scp" {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		p := filepath.Join(root, "System32", "OpenSSH", name+".exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return exec.LookPath(name)
}

// prepare keeps the program from opening a console window.
func prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
}
