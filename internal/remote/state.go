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
	"regexp"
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
	// Unfinished is true until a sync of this folder with the server did
	// everything for the first time. Up to 1.4.2 nothing says it, and 1.4.3
	// writes only true; see broken.
	Unfinished *bool `json:"unfinished,omitempty"`
	// Token is the last entry of the server's change list that this side has
	// seen. When the server does not know it any more, the server went back
	// in time and Files says nothing about it.
	Token string `json:"token,omitempty"`
	// Files are the size, the server's time in seconds and the time here in
	// nanoseconds.
	Files map[string][3]int64 `json:"files"`
	// Areas are the latest marks of the shared folders, "<here> <server>".
	Areas map[string]string `json:"areas,omitempty"`
	// Sent are the new files of the last step that changed the server, until
	// its answer is here.
	Sent  *sent                 `json:"sent,omitempty"`
	Hosts map[string]*HostState `json:"hosts,omitempty"`

	saved []byte // as on disk
}

// sent are files that are on the server when Word is in its change list. When
// the answer of the server was lost and one of them is missing there later,
// another computer deleted it.
type sent struct {
	Word  string              `json:"word"`
	Files map[string][3]int64 `json:"files"`
}

// The client id is part of folder names on the server and the words are search
// patterns there, but the state file can be written by every host that uses
// the folder.
var (
	clientRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
	wordRe   = regexp.MustCompile(`^[0-9a-f]{16}(-part)?$`)
	marksRe  = regexp.MustCompile(`^[0-9a-f]{16} [0-9a-f]{16}$`)
)

// loadState reads the state file. A missing or broken one is a first sync.
func loadState(env *core.Env) (*state, error) {
	path := core.RemoteStatePath(env.ShareRoot, env.Remote.Target)
	s := &state{Version: 1, Target: env.Remote.Target.String()}
	data, err := core.ReadFile(path)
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
		s.Files = map[string][3]int64{}
	}
	if s.Areas == nil {
		s.Areas = map[string]string{}
	}
	if !wordRe.MatchString(s.Token) {
		s.Token = ""
	}
	for a, m := range s.Areas {
		if !marksRe.MatchString(m) {
			delete(s.Areas, a)
		}
	}
	if s.Sent != nil && !wordRe.MatchString(s.Sent.Word) {
		s.Sent = nil
	}
	if s.Hosts == nil {
		s.Hosts = map[string]*HostState{}
	}
	for name, h := range s.Hosts {
		if h == nil {
			delete(s.Hosts, name)
		}
	}
	if !clientRe.MatchString(s.Client) {
		if s.Client, err = randomID(); err != nil {
			return nil, err
		}
	}
	s.setUnfinished(s.unfinished(env.ShareRoot))
	return s, nil
}

func (s *state) setUnfinished(is bool) { s.Unfinished = &is }

// unfinished reports whether the exchange at root lacks its first whole sync. A
// state that does not say it is one of an earlier version, and tells by what is
// in it: a sync has a token as soon as it knows the shared files, a mirror that
// was fetched has an id or at least its host.json here, and after the first
// sync a host that uses the folder has sent its own mirror.
func (s *state) unfinished(root string) bool {
	if s.Unfinished != nil {
		return *s.Unfinished
	}
	if s.Token == "" {
		return true
	}
	sent := false
	for name, h := range s.Hosts {
		if h == nil {
			continue
		}
		if m, _, _ := readMirror(root, name); h.Fetched && h.ID == "" && !m.complete() {
			return true
		}
		sent = sent || !h.Fetched
	}
	return !sent
}

// Unfinished reports whether the exchange at root still lacks its first whole
// sync with the server: there was none, or it broke.
func Unfinished(root string, t core.Target) bool {
	var s state
	data, err := core.ReadFile(core.RemoteStatePath(root, t))
	return err != nil || json.Unmarshal(data, &s) != nil || s.Target != t.String() || s.unfinished(root)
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
		l[p] = untriple(f)
	}
	return l
}

func (s *state) setBase(l Listing) {
	s.Files = make(map[string][3]int64, len(l))
	for p, f := range l {
		s.Files[p] = f.triple()
	}
}

func (f File) triple() [3]int64 { return [3]int64{f.Size, f.Mtime, f.Nanos} }

func untriple(t [3]int64) File { return File{Size: t[0], Mtime: t[1], Nanos: t[2]} }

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
// the server, for doctor, status and the session start, which do not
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
	// Late is how many files changed during the sync, on either side, and were
	// left to the next one.
	Late int `json:"late,omitempty"`
	// Conflicts are the copies in .conflicts/, relative to the share root.
	Conflicts []string `json:"conflicts,omitempty"`
	// Refused says why the mirror of this host is not sent, "" when it is.
	Refused string `json:"refused,omitempty"`
	// Notes are lasting facts, such as a host that was removed on the
	// server or another host that was refused.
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
	data, err := core.ReadFile(statusPath(env))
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

// KnownTargets lists the servers that the exchange at root was synced with,
// from any host.
func KnownTargets(root string) []string {
	dir := filepath.Join(root, core.RemoteStateDir)
	files, _ := os.ReadDir(dir)
	var out []string
	for _, f := range files {
		var s state
		if data, err := core.ReadFile(filepath.Join(dir, f.Name())); err == nil && json.Unmarshal(data, &s) == nil {
			if _, err := core.ParseTarget(s.Target); err == nil {
				out = append(out, s.Target)
			}
		}
	}
	return compact(out)
}

// Problem says in one sentence what went wrong at the last sync and what can
// be done, "" when it worked.
func (s Status) Problem() string {
	if s.LastError == "" {
		return ""
	}
	text := s.LastError
	if s.Fix != "" {
		text += "; " + s.Fix
	}
	if s.Waiting > 0 {
		text += "; " + plural(s.Waiting, "change waits", "changes wait") + " here"
	}
	return text
}

// Summary describes the server of this host for a session: its address, the
// last sync, and what is wrong. It is "" without a server and never uses the
// network.
func Summary(env *core.Env) string {
	if env.RemoteErr != nil {
		return fmt.Sprintf("The server is not used: %v; correct it in %s.", env.RemoteErr, env.ConfigPath())
	}
	if !env.HasRemote() {
		return ""
	}
	name := "Server " + env.Remote.Target.String()
	s, ok := ReadStatus(env)
	if !ok {
		return name + ": not synced yet."
	}
	text := name + ": last sync " + core.FormatTime(s.LastSuccess)
	if s.Method != "" {
		text += " with " + s.Method
	}
	text += "."
	if s.LastSuccess.IsZero() {
		text = name + ": not synced yet."
	}
	if p := s.Problem(); p != "" {
		text += " Problem at the last try: " + p + "."
	} else if s.Waiting > 0 {
		text += " " + plural(s.Waiting, "change waits", "changes wait") + " for the next sync."
	}
	if s.Late > 0 && s.LastError == "" {
		text += " " + plural(s.Late, "file", "files") + " changed during that sync; the next one looks again."
	}
	if s.Refused != "" {
		text += " PROBLEM, tell the user: nothing new of this host reaches the server: " + s.Refused + "."
	}
	if n := len(s.Conflicts); n > 0 {
		text += fmt.Sprintf(" %s on two hosts at once; the other version is in %s; the skill /claude-exchange settles that.",
			plural(n, "file was changed", "files were changed"), filepath.Join(env.ShareRoot, conflictDir))
	}
	return text
}
