//go:build !windows

package remote

import (
	"os"
	"runtime"
	"syscall"
)

// flush writes the files that were just put below dir to the disk, before
// anything records that they are there.
func flush(dir string, _ []string) error {
	nr := map[string]uintptr{"amd64": 306, "arm64": 267}[runtime.GOARCH]
	if runtime.GOOS == "linux" && nr != 0 {
		if f, err := os.Open(dir); err == nil {
			defer f.Close()
			if _, _, errno := syscall.Syscall(nr, f.Fd(), 0, 0); errno == 0 { // syncfs
				return nil
			} else if errno != syscall.ENOSYS && errno != syscall.EINVAL {
				return errno
			}
		}
	}
	syscall.Sync()
	return nil
}
