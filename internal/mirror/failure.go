package mirror

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// The outcome of the last sync that failed, wholly or for single files, is
// kept in the state dir until one works: most runs are in the background, and
// nobody sees what they print. A sync with administrator rights (root) can
// read what the scheduled one cannot, so the two have a file each, and a run
// with those rights never touches the record of the runs without.
const (
	failureFile         = "sync-error.json"
	failureFileElevated = "sync-error-elevated.json"
	// maxFailed is how many files and folders one record names.
	maxFailed = 100
)

// elevated is a variable for tests.
var elevated = core.Elevated

// FailedPath is a file or folder that a run could not mirror.
type FailedPath struct {
	Path string `json:"path"`
	// Error is a whole sentence that names the path.
	Error  string `json:"error"`
	Folder bool   `json:"folder,omitempty"`
	Denied bool   `json:"denied,omitempty"` // the rights are missing
}

// FailingPath is a FailedPath with its past.
type FailingPath struct {
	FailedPath
	Since time.Time `json:"since"`
	Syncs int       `json:"syncs"` // in a row
}

// Failure is the record of one kind of sync.
type Failure struct {
	Host string `json:"host"`
	// Since and Error are about a run that failed as a whole.
	Since time.Time     `json:"since,omitzero"`
	Error string        `json:"error,omitempty"`
	Files []FailingPath `json:"files,omitempty"`
	More  int           `json:"more,omitempty"` // failed paths that Files does not name
	// Background is true when the timer or a session hook ran the last sync.
	Background bool `json:"background,omitempty"`
	// Elevated is true for the syncs with administrator rights.
	Elevated bool `json:"-"`
}

func failurePath(env *core.Env, elevated bool) string {
	name := failureFile
	if elevated {
		name = failureFileElevated
	}
	return filepath.Join(env.StateDir, name)
}

// RecordFailure keeps the error of a sync that ended before its mirror run.
func RecordFailure(env *core.Env, background bool, err error) {
	recordOutcome(env, Report{}, background, err)
}

// recordOutcome keeps what went wrong in a run, or forgets the earlier errors
// after a run without any. A run that another one replaced, that was
// interrupted or that found no exchange says nothing about the mirror.
func recordOutcome(env *core.Env, rep Report, background bool, err error) {
	if errors.Is(err, ErrBusy) || errors.Is(err, ErrInterrupted) || errors.Is(err, core.ErrShareUnavailable) {
		return
	}
	full := elevated()
	if err == nil && len(rep.Failed) == 0 {
		// What works without administrator rights works with them.
		_ = os.Remove(failurePath(env, true))
		if !full {
			_ = os.Remove(failurePath(env, false))
		}
		return
	}
	old, _ := readFailure(env, full)
	now := env.Now().UTC()
	f := Failure{Host: env.Host, Background: background}
	if err != nil {
		f.Error, f.Since = oneLine(err.Error()), now
		if old.Error != "" {
			f.Since = old.Since
		}
		f.Files, f.More = old.Files, old.More // nobody looked
	} else {
		before := map[string]FailingPath{}
		for _, p := range old.Files {
			before[p.Path] = p
		}
		failed := slices.SortedFunc(slices.Values(rep.Failed), func(a, b FailedPath) int { return strings.Compare(a.Path, b.Path) })
		for i, p := range failed {
			if i == maxFailed {
				f.More = len(failed) - maxFailed
				break
			}
			since, syncs := now, 1
			if b, ok := before[p.Path]; ok {
				since, syncs = b.Since, b.Syncs+1
			}
			f.Files = append(f.Files, FailingPath{p, since, syncs})
		}
	}
	if data, err := json.MarshalIndent(f, "", "  "); err == nil {
		_ = core.AtomicWrite(failurePath(env, full), append(data, '\n'), 0o644)
	}
}

func readFailure(env *core.Env, elevated bool) (f Failure, ok bool) {
	data, err := core.ReadFile(failurePath(env, elevated))
	if err != nil || json.Unmarshal(data, &f) != nil || f.Host != env.Host || f.Error == "" && len(f.Files) == 0 {
		return Failure{}, false
	}
	f.Elevated = elevated
	return f, true
}

// Problem says why nothing new of this host reaches the exchange, with what to
// do about it, "" when the last run worked or failed only for single files.
func Problem(env *core.Env) string {
	for _, full := range []bool{false, true} {
		if f, _ := readFailure(env, full); f.Error != "" {
			return fmt.Sprintf("since %s nothing new of this host reaches the exchange, because every sync fails: %s",
				core.FormatTime(f.Since), core.NoControls(f.Error))
		}
	}
	return ""
}

// Failing is the record of the files and folders that the last sync could not
// mirror; its Files are empty when there are none.
func Failing(env *core.Env) Failure {
	for _, full := range []bool{false, true} {
		if f, _ := readFailure(env, full); f.Error == "" && len(f.Files) > 0 {
			return f
		}
	}
	return Failure{}
}

// FileProblem is one line about the files and folders that more than one sync
// in a row could not mirror, "" when there are none. One that failed once is
// not worth a word: another program may have had it open.
func FileProblem(env *core.Env) string {
	f := Failing(env)
	var first FailingPath
	n := 0
	for _, p := range f.Files {
		if p.Syncs < 2 {
			continue
		}
		if n++; n == 1 || p.Syncs > first.Syncs {
			first = p
		}
	}
	if n == 0 {
		return ""
	}
	if n == len(f.Files) {
		n += f.More
	}
	others := ""
	if n > 1 {
		others = fmt.Sprintf(" and %d more", n-1)
	}
	return fmt.Sprintf("%d syncs in a row, since %s, could not mirror %s%s; the rest is on the exchange; claude-exchange doctor says how to repair it",
		first.Syncs, core.FormatTime(first.Since), core.NoControls(first.Path), others)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
