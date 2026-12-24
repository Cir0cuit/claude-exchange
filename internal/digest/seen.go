package digest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// seenFile is <state dir>/seen.json. items reads its Memory map too.
type seenFile struct {
	// Announced is the fingerprint of the news last shown at a startup, and
	// AnnouncedKeys that news item by item: only an item not in it makes
	// the news line come back.
	Announced     string   `json:"announced"`
	AnnouncedKeys []string `json:"announced_keys,omitempty"`
	// ToolsSeen and MemoriesSeen map a shared tool / memory name to the
	// stamp (file mtime, RFC3339) it had when the news was last shown.
	ToolsSeen    map[string]string `json:"tools_seen"`
	MemoriesSeen map[string]string `json:"memories_seen"`
	// Memory maps a host to the time up to which its auto-memory files
	// were reviewed (RFC3339).
	Memory map[string]string `json:"memory"`
}

func seenPath(env *core.Env) string {
	return filepath.Join(env.StateDir, "seen.json")
}

// loadSeen reads seen.json. A missing or damaged file counts as "nothing
// seen yet": the worst outcome is one repeated announcement.
func loadSeen(env *core.Env) seenFile {
	var s seenFile
	if data, err := os.ReadFile(seenPath(env)); err == nil {
		if json.Unmarshal(data, &s) != nil {
			s = seenFile{}
		}
	}
	if s.ToolsSeen == nil {
		s.ToolsSeen = map[string]string{}
	}
	if s.MemoriesSeen == nil {
		s.MemoriesSeen = map[string]string{}
	}
	if s.Memory == nil {
		s.Memory = map[string]string{}
	}
	return s
}

func saveSeen(env *core.Env, s seenFile) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode the seen state: %w", err)
	}
	if err := core.AtomicWrite(seenPath(env), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("cannot save %s: %w", seenPath(env), err)
	}
	return nil
}

// MarkMemorySeen records in seen.json that the auto-memory files of host
// up to time t have been reviewed, so they no longer count as news and
// items.Diff no longer lists them as memory items.
func MarkMemorySeen(env *core.Env, host string, t time.Time) error {
	if !core.ValidHost(host) {
		return fmt.Errorf("%q is not a host name", host)
	}
	s := loadSeen(env)
	s.Memory[host] = t.UTC().Format(time.RFC3339Nano)
	return saveSeen(env, s)
}
