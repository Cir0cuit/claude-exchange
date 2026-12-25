package install

import (
	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// HandOver runs the installed program in place of this one, when this one is
// the former program of a host that has moved to the present names (Migrate).
// Sessions that were open meanwhile still call it. The program of a Python
// package does the same (handOverPackage). It returns the exit code, and false
// when this program has to do the work itself.
func HandOver(args []string) (code int, done bool) {
	exe, err := runningProgram()
	if err != nil {
		return 0, false
	}
	if code, done := handOverPackage(exe, args); done {
		return code, true
	}
	next := core.Successor(exe)
	if next == "" || !isFile(next) || isSameFile(next, exe) {
		return 0, false
	}
	return runInstead(next, args)
}
