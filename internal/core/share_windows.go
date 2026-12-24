//go:build windows

package core

import (
	"syscall"
	"unsafe"
)

var (
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrives = kernel32.NewProc("GetLogicalDrives")
	procGetDriveTypeW    = kernel32.NewProc("GetDriveTypeW")
	procGetDiskFreeSpace = kernel32.NewProc("GetDiskFreeSpaceExW")
)

const (
	driveRemote = 4
	driveCDROM  = 5
)

// shareCandidates returns <L>:\claude-exchange for every present local drive
// D..Z. Network and optical drives are skipped: they can be slow to answer.
func shareCandidates() []string {
	mask, _, _ := procGetLogicalDrives.Call()
	var out []string
	for l := 'D'; l <= 'Z'; l++ {
		if mask&(1<<uint(l-'A')) == 0 {
			continue
		}
		root := string(l) + `:\`
		p, err := syscall.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		typ, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(p)))
		if typ == driveRemote || typ == driveCDROM {
			continue
		}
		out = append(out, root+ShareFolder)
	}
	return out
}
