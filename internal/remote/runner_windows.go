//go:build windows

package remote

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	createNoWindow       = 0x08000000
	createSuspended      = 0x00000004
	jobExtendedLimits    = 9      // JobObjectExtendedLimitInformation
	jobKillOnClose       = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	processTerminate     = 0x0001
	processSetQuota      = 0x0100
	processSuspendResume = 0x0800
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procCreateJob    = kernel32.NewProc("CreateJobObjectW")
	procSetJob       = kernel32.NewProc("SetInformationJobObject")
	procAssignJob    = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJob = kernel32.NewProc("TerminateJobObject")
	procResume       = syscall.NewLazyDLL("ntdll.dll").NewProc("NtResumeProcess")
)

// jobLimits is JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
type jobLimits struct {
	PerProcessTime, PerJobTime int64
	Flags                      uint32
	MinWorkingSet, MaxWorking  uintptr
	ActiveProcesses            uint32
	Affinity                   uintptr
	Priority, Scheduling       uint32
	IO                         [6]uint64
	Memory                     [4]uintptr
}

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

// run runs the program in a job, so that it and the ssh that scp and rsync start
// end when the sync is stopped, and also when it is killed: Windows then closes
// the job. The next sync takes the lock over at once and must not find a
// transfer that still writes into the staging folder. Without a job, which only
// very old systems refuse, the program runs all the same. It starts suspended
// and goes on when it is in the job, so that nothing it starts is left out.
func run(cmd *exec.Cmd) error {
	job, _, _ := procCreateJob.Call(0, 0)
	if job == 0 {
		return cmd.Run()
	}
	defer syscall.CloseHandle(syscall.Handle(job))
	limit := func(flags uint32) {
		l := jobLimits{Flags: flags}
		_, _, _ = procSetJob.Call(job, jobExtendedLimits, uintptr(unsafe.Pointer(&l)), unsafe.Sizeof(l))
	}
	limit(jobKillOnClose)
	cmd.Cancel = func() error {
		_, _, _ = procTerminateJob.Call(job, 1)
		return cmd.Process.Kill()
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := release(cmd.Process.Pid, job); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	err := cmd.Wait()
	limit(0) // what goes on after the end, a shared connection of ssh, may stay
	return err
}

// release puts the suspended process pid into the job and lets it go on.
func release(pid int, job uintptr) error {
	p, err := syscall.OpenProcess(processTerminate|processSetQuota|processSuspendResume, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("cannot open the started program: %w", err)
	}
	defer syscall.CloseHandle(p)
	_, _, _ = procAssignJob.Call(job, uintptr(p))
	if status, _, _ := procResume.Call(uintptr(p)); status != 0 {
		return fmt.Errorf("cannot continue the started program (status %#x)", status)
	}
	return nil
}
