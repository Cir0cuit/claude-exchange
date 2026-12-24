package remote

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// state is <share>/.remote/<hash of the target>.json: what both sides had
// after the last sync. It lies in the exchange, so every operating system
// that uses the folder has the same one, and it is as old as the folder when
// that is restored from a backup.
type state struct {
	Version int    `json:"version"`
	Target  string `json:"target"`
	// Client tells this folder from other folders that sync with the server.
	Client string `json:"client"`
	// Token is the last entry of the server's change list that this side has
	// seen. When the server does not know it any more, the server went back
	// in time and Files says nothing about it.
	Token string                `json:"token,omitempty"`
	Files map[string][2]int64   `json:"files"`
	Hosts map[string]*HostState `json:"hosts,omitempty"`

	saved []byte // as on disk
}

// loadState reads the state file. A missing or broken one is a first sync.
func loadState(env *core.Env) (*state, error) {
	path := core.RemoteStatePath(env.ShareRoot, env.Remote.Target)
	s := &state{Version: 1, Target: env.Remote.Target.String()}
	data, err := os.ReadFile(path)
	if err == nil {
		var got state
		if json.Unmarshal(data, &got) == nil && got.Version == 1 && got.Target == s.Target {
			s = &got
			s.saved = data
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if s.Files == nil {
		s.Files = map[string][2]int64{}
	}
	if s.Hosts == nil {
		s.Hosts = map[string]*HostState{}
	}
	for name, h := range s.Hosts {
		if h == nil {
			delete(s.Hosts, name)
		}
	}
	if s.Client == "" {
		if s.Client, err = randomID(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// save writes the state when it changed.
func (s *state) save(env *core.Env) error {
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("cannot encode the state of the last sync: %w", err)
	}
	data = append(data, '\n')
	if bytes.Equal(data, s.saved) {
		return nil
	}
	path := core.RemoteStatePath(env.ShareRoot, env.Remote.Target)
	if err := core.MkdirShare(filepath.Dir(path)); err != nil {
		return err
	}
	if err := core.AtomicWrite(path, data, 0o666); err != nil {
		return fmt.Errorf("cannot save the state of the last sync: %w", err)
	}
	s.saved = data
	return nil
}

// base is the state as a listing, nil when known is false.
func (s *state) base(known bool) Listing {
	if !known || s.Token == "" {
		return nil
	}
	l := make(Listing, len(s.Files))
	for p, f := range s.Files {
		l[p] = File{Size: f[0], Mtime: f[1]}
	}
	return l
}

func (s *state) setBase(l Listing) {
	s.Files = make(map[string][2]int64, len(l))
	for p, f := range l {
		s.Files[p] = [2]int64{f.Size, f.Mtime}
	}
}

func (s *state) host(name string) *HostState {
	h := s.Hosts[name]
	if h == nil {
		h = &HostState{}
		s.Hosts[name] = h
	}
	return h
}

func randomID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("cannot create a random id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Status is <state dir>/remote-status.json: the outcome of the last sync with
// the server, for doctor, exchange_status and the session start, which do not
// use the network themselves.
type Status struct {
	Target      string    `json:"target"`
	Method      string    `json:"method,omitempty"`
	LastTry     time.Time `json:"last_try"`
	LastSuccess time.Time `json:"last_success"`
	// LastError is "" after a sync that worked; Fix says what to do.
	LastError string `json:"last_error,omitempty"`
	Kind      Kind   `json:"kind,omitempty"`
	Fix       string `json:"fix,omitempty"`
	// Waiting is how many changes of this side are not on the server yet.
	Waiting int `json:"waiting"`
	// Conflicts are the copies in .conflicts/, relative to the share root.
	Conflicts []string `json:"conflicts,omitempty"`
	// Notes are lasting facts, such as a host that was removed on the
	// server or one that was refused.
	Notes []string `json:"notes,omitempty"`
	// ClockOff is the server's clock minus this host's, in seconds.
	ClockOff int64 `json:"clock_off,omitempty"`
}

func statusPath(env *core.Env) string {
	return filepath.Join(env.StateDir, "remote-status.json")
}

// ReadStatus returns the outcome of the last sync with the configured server.
// ok is false when there was none yet.
func ReadStatus(env *core.Env) (s Status, ok bool) {
	data, err := os.ReadFile(statusPath(env))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return Status{}, false
	}
	if env.HasRemote() && s.Target != env.Remote.Target.String() {
		return Status{}, false
	}
	return s, true
}

func writeStatus(env *core.Env, s Status) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode the status of the server: %w", err)
	}
	return core.AtomicWrite(statusPath(env), append(data, '\n'), 0o644)
}
