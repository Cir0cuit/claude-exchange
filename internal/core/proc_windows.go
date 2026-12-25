//go:build windows

package core

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
	tokenElevation                 = 20
)

// processAlive reports whether pid is a running process. Access denied means
// it exists but belongs to someone else.
func processAlive(pid int) bool {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return errors.Is(err, syscall.ERROR_ACCESS_DENIED)
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}

var procQuerySystemInformation = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQuerySystemInformation")

// systemTimeOfDay is SYSTEM_TIMEOFDAY_INFORMATION, class 3 of
// NtQuerySystemInformation.
type systemTimeOfDay struct {
	BootTime, CurrentTime, TimeZoneBias int64
	TimeZoneID, _                       uint32
	BootTimeBias, SleepTimeBias         uint64
}

// runningSystem names the system that runs here since its last start, "" when
// that cannot be told. The id of the installation and the computer name are not
// enough: a cloned disk has the same ones. BootTime moves with the clock, and
// BootTimeBias says by how much; if it did not, the name would only change.
func runningSystem() string {
	var t systemTimeOfDay
	if procQuerySystemInformation.Find() != nil {
		return ""
	}
	status, _, _ := procQuerySystemInformation.Call(3, uintptr(unsafe.Pointer(&t)), unsafe.Sizeof(t), 0)
	machine := registryText(`SOFTWARE\Microsoft\Cryptography`, "MachineGuid")
	name, err := os.Hostname()
	if status != 0 || t.BootTime == 0 || machine == "" || err != nil {
		return ""
	}
	return HashString(fmt.Sprint(machine, " ", name, " ", t.BootTime-int64(t.BootTimeBias)))
}

// Elevated reports whether this process may do more than the user's other
// programs: it was started as administrator.
func Elevated() bool {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	var on, size uint32
	err = syscall.GetTokenInformation(token, tokenElevation, (*byte)(unsafe.Pointer(&on)), uint32(unsafe.Sizeof(on)), &size)
	return err == nil && on != 0
}
