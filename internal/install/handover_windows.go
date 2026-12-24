//go:build windows

package install

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

const createNoWindow = 0x08000000

// runInstead runs program with the input and output of this process and waits
// for it; it reports false when that does not start.
func runInstead(program string, args []string) (int, bool) {
	cmd := exec.Command(program, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if cp, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleCP").Call(); cp == 0 {
		// Without a console of our own the program would open a window.
		hideWindow(cmd)
	}
	// Ctrl+C reaches both; the program decides what it means.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return 0, false
	}
	_ = cmd.Wait()
	return cmd.ProcessState.ExitCode(), true
}

// hideWindow keeps a program that is started in the background from opening a
// console window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
}
