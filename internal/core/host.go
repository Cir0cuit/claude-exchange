package core

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// HostInfo is the content of hosts/<host>/host.json.
type HostInfo struct {
	Host       string
	OS         string
	OSPretty   string
	Hostname   string
	User       string
	Home       string
	ClaudeDir  string
	CxVersion  string
	LastSync   time.Time
	LastChange time.Time
}

type hostInfoJSON struct {
	Host       string `json:"host"`
	OS         string `json:"os"`
	OSPretty   string `json:"os_pretty"`
	Hostname   string `json:"hostname"`
	User       string `json:"user"`
	Home       string `json:"home"`
	ClaudeDir  string `json:"claude_dir"`
	CxVersion  string `json:"cx_version"`
	LastSync   string `json:"last_sync"`
	LastChange string `json:"last_change"`
}

func formatRFC3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func parseRFC3339(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// MarshalJSON writes the snake_case layout of DESIGN §2; zero times become "".
func (h HostInfo) MarshalJSON() ([]byte, error) {
	return json.Marshal(hostInfoJSON{
		Host: h.Host, OS: h.OS, OSPretty: h.OSPretty, Hostname: h.Hostname,
		User: h.User, Home: h.Home, ClaudeDir: h.ClaudeDir, CxVersion: h.CxVersion,
		LastSync: formatRFC3339(h.LastSync), LastChange: formatRFC3339(h.LastChange),
	})
}

// UnmarshalJSON reads host.json; unparsable times are left zero.
func (h *HostInfo) UnmarshalJSON(data []byte) error {
	var j hostInfoJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	// The texts are shown to the user and to sessions.
	for _, s := range []*string{&j.Host, &j.OS, &j.OSPretty, &j.Hostname, &j.User, &j.Home, &j.ClaudeDir, &j.CxVersion} {
		*s = NoControls(*s)
	}
	*h = HostInfo{
		Host: j.Host, OS: j.OS, OSPretty: j.OSPretty, Hostname: j.Hostname,
		User: j.User, Home: j.Home, ClaudeDir: j.ClaudeDir, CxVersion: j.CxVersion,
		LastSync: parseRFC3339(j.LastSync), LastChange: parseRFC3339(j.LastChange),
	}
	return nil
}

// ReadHostInfo reads a host.json file.
func ReadHostInfo(path string) (HostInfo, error) {
	var h HostInfo
	data, err := ReadFile(path)
	if err != nil {
		return h, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return h, fmt.Errorf("%s is not valid host information: %w", path, err)
	}
	return h, nil
}

// WriteHostInfo writes a host.json file atomically with share permissions,
// creating its directory.
func WriteHostInfo(path string, h HostInfo) error {
	if err := MkdirShare(filepath.Dir(path)); err != nil {
		return err
	}
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode host information: %w", err)
	}
	return AtomicWrite(path, append(data, '\n'), 0o666)
}

// SameInstall reports whether theirs (a host.json on the share) can describe
// the same install as mine: one Claude folder of one user on one system. A
// second home folder on the same computer is another install. Fields empty on
// either side are not compared; os_pretty is compared by its first word (the
// distribution or "Windows"), so an upgrade from Fedora 44 to 45 still matches.
// When they differ, reason names the first difference in plain words.
func SameInstall(theirs, mine HostInfo) (same bool, reason string) {
	differs := func(a, b string) bool { return a != "" && b != "" && !strings.EqualFold(a, b) }
	firstWord := func(s string) string {
		if f := strings.Fields(s); len(f) > 0 {
			return f[0]
		}
		return ""
	}
	switch {
	case differs(theirs.OS, mine.OS):
		return false, fmt.Sprintf("it belongs to %s, this is %s", theirs.OS, mine.OS)
	case differs(theirs.User, mine.User):
		return false, fmt.Sprintf("it belongs to user %s, this is user %s", theirs.User, mine.User)
	case differs(firstWord(theirs.OSPretty), firstWord(mine.OSPretty)):
		return false, fmt.Sprintf("it belongs to %s, this is %s", theirs.OSPretty, mine.OSPretty)
	case differs(theirs.Hostname, mine.Hostname):
		return false, fmt.Sprintf("it belongs to computer %s, this is %s", theirs.Hostname, mine.Hostname)
	}
	system := firstNonEmpty(mine.OS, theirs.OS)
	switch {
	case !SameFolder(system, theirs.Home, mine.Home):
		return false, fmt.Sprintf("its home folder is %s, the one here is %s", theirs.Home, mine.Home)
	case !SameFolder(system, theirs.ClaudeDir, mine.ClaudeDir):
		return false, fmt.Sprintf("its Claude folder is %s, the one here is %s", theirs.ClaudeDir, mine.ClaudeDir)
	}
	return true, ""
}

// SameFolder reports whether a and b, paths on system, can name one folder. On
// Windows letter case and the kind of slash do not count. Paths that are
// written differently can still lead to one folder, through a link for example;
// that is looked up when they are of the system that runs here.
func SameFolder(system, a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	clean := func(p string) string {
		p = NoControls(p) // as host.json is read
		if system == "windows" {
			p = strings.ReplaceAll(p, `\`, "/")
		}
		return path.Clean(p)
	}
	ca, cb := clean(a), clean(b)
	if ca == cb || (system == "windows" && strings.EqualFold(ca, cb)) {
		return true
	}
	return system == runtime.GOOS && filepath.IsAbs(a) && filepath.IsAbs(b) && sameFile(a, b)
}

// InUseIn reports whether home is another home folder on this computer that has
// the mirror with this id in its state. When the state here has it too, one of
// the two is a copy of the other, or both use one. A home folder that was moved
// is not there any more.
func (e *Env) InUseIn(home, id string) bool {
	return filepath.IsAbs(home) && !SameFolder(e.OS, home, e.Home) && ReadOwnMirrors(defaultDirs(home, true).state).Has(id)
}

// Describe names a host.json's install for messages: "Debian GNU/Linux (user
// alex, computer debian)", leaving out what is unknown.
func (h HostInfo) Describe() string {
	who := firstNonEmpty(h.OSPretty, h.OS, "an unknown OS")
	var extra []string
	if h.User != "" {
		extra = append(extra, "user "+h.User)
	}
	if h.Hostname != "" {
		extra = append(extra, "computer "+h.Hostname)
	}
	if len(extra) > 0 {
		who += " (" + strings.Join(extra, ", ") + ")"
	}
	return who
}
