package remote

import "syscall"

// endWithParent stops the program when this process is killed. The next sync
// takes the lock over at once then, and must not find a transfer that still
// writes into the staging folder.
func endWithParent(attr *syscall.SysProcAttr) { attr.Pdeathsig = syscall.SIGTERM }
