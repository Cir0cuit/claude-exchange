package mirror

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// failureFile in the state dir says why the mirror of this host stands still.
// It is there from the first run that failed until one that worked: most runs
// are in the background, and nobody sees what they print.
const failureFile = "sync-error.json"

type failure struct {
	Host  string    `json:"host"`
	Since time.Time `json:"since"`
	Error string    `json:"error"`
}

// recordOutcome keeps the error of a run, or forgets the earlier one after a
// run that worked. A run that another one replaced, that was interrupted or
// that found no exchange says nothing about the mirror.
func recordOutcome(env *core.Env, err error) {
	path := filepath.Join(env.StateDir, failureFile)
	switch {
	case err == nil:
		_ = os.Remove(path)
		return
	case errors.Is(err, ErrBusy), errors.Is(err, ErrInterrupted), errors.Is(err, core.ErrShareUnavailable):
		return
	}
	f := failure{Host: env.Host, Since: env.Now().UTC(), Error: strings.Join(strings.Fields(err.Error()), " ")}
	if old, ok := readFailure(env); ok {
		f.Since = old.Since
		if f == old {
			return
		}
	}
	if data, err := json.MarshalIndent(f, "", "  "); err == nil {
		_ = core.AtomicWrite(path, append(data, '\n'), 0o644)
	}
}

func readFailure(env *core.Env) (f failure, ok bool) {
	data, err := os.ReadFile(filepath.Join(env.StateDir, failureFile))
	if err != nil || json.Unmarshal(data, &f) != nil || f.Error == "" || f.Host != env.Host {
		return failure{}, false
	}
	return f, true
}

// Problem says why nothing new of this host reaches the exchange, with what to
// do about it, "" when the last run worked.
func Problem(env *core.Env) string {
	f, ok := readFailure(env)
	if !ok {
		return ""
	}
	return fmt.Sprintf("since %s nothing new of this host reaches the exchange, because every sync fails: %s",
		core.FormatTime(f.Since), core.NoControls(f.Error))
}
