//go:build !windows

package review

import (
	"os"
	"syscall"
)

// endSignals are the signals that end the page without an answer: an
// interrupt, a request to stop, and the hangup of a closed terminal.
var endSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
