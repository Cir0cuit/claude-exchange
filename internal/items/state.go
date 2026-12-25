package items

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func decisionsPath(env *core.Env) string {
	return filepath.Join(env.StateDir, "decisions.json")
}

// loadDecisions reads <state dir>/decisions.json; a missing file is empty.
func loadDecisions(env *core.Env) (map[string]Decision, error) {
	path := decisionsPath(env)
	data, err := core.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Decision{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the decisions file %s: %w", path, err)
	}
	m, err := parseDecisions(data)
	if err != nil {
		return nil, fmt.Errorf("the decisions file %s is damaged (%v); repair or delete it", path, err)
	}
	return m, nil
}

// parseDecisions reads the content of a decisions file. A file that holds
// the JSON value null has no decisions, and a record whose value is null is
// no record: it is left out, as if the key were not there.
func parseDecisions(data []byte) (map[string]Decision, error) {
	var raw map[string]*Decision
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	m := make(map[string]Decision, len(raw))
	for key, d := range raw {
		if d != nil {
			m[key] = *d
		}
	}
	return m, nil
}

// loadHostDecisions reads another host's decisions as mirrored to
// hosts/<host>/state/decisions.json; anything unreadable counts as none.
func loadHostDecisions(env *core.Env, host string) map[string]Decision {
	data, err := core.ReadFile(filepath.Join(env.HostDir(host), "state", "decisions.json"))
	if err != nil {
		return map[string]Decision{}
	}
	m, err := parseDecisions(data)
	if err != nil {
		return map[string]Decision{}
	}
	return m
}

// Waiting for the decisions lock: core.Lock does not wait, and another claude-exchange
// process (a second session, the review page) holds it only for one write.
const decisionsLockWait = 25 * time.Millisecond

// decisionsLockLimit is a variable so tests need not wait the full time.
var decisionsLockLimit = 15 * time.Second

// writeDecisions writes the decisions file. Tests replace it to count the
// writes of one call.
var writeDecisions = core.AtomicWrite

// saveDecisions records every decision in updates ("<id>@<host>" → decision)
// with one read and one atomic write of decisions.json, under the lock
// "decisions", so two claude-exchange processes recording at once lose nothing. It waits
// up to decisionsLockLimit for the lock.
func saveDecisions(env *core.Env, updates map[string]Decision) error {
	if len(updates) == 0 {
		return nil
	}
	var unlock func()
	deadline := time.Now().Add(decisionsLockLimit)
	for {
		var err error
		unlock, err = core.Lock(env.StateDir, "decisions")
		if err == nil {
			break
		}
		if !errors.Is(err, core.ErrLocked) {
			return fmt.Errorf("cannot save the decisions: %w", err)
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("cannot save the decisions: another claude-exchange process is still writing them (%s); try again", filepath.Join(env.StateDir, "decisions.lock"))
		}
		time.Sleep(decisionsLockWait)
	}
	defer unlock()

	m, err := loadDecisions(env)
	if err != nil {
		return err
	}
	for key, d := range updates {
		m[key] = d
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode the decisions: %w", err)
	}
	if err := writeDecisions(decisionsPath(env), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("cannot save the decisions: %w", err)
	}
	return nil
}

// loadSeenMemory reads seen.json's "memory" map (host → time). The file
// belongs to the digest; anything unreadable counts as "never seen".
func loadSeenMemory(env *core.Env) map[string]time.Time {
	out := map[string]time.Time{}
	data, err := core.ReadFile(filepath.Join(env.StateDir, "seen.json"))
	if err != nil {
		return out
	}
	var seen struct {
		Memory map[string]any `json:"memory"`
	}
	if json.Unmarshal(data, &seen) != nil {
		return out
	}
	for host, v := range seen.Memory {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			out[host] = t
		}
	}
	return out
}
