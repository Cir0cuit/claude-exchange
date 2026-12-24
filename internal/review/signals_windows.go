package review

import (
	"os"
	"syscall"
)

// endSignals are the signals that end the page without an answer.
var endSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}
