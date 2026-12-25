// Package core holds what every part of claude-exchange shares: configuration and paths,
// share discovery, locking, file helpers, text helpers and detached spawning.
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
)

// Version is set at build time with -ldflags "-X github.com/Cir0cuit/claude-exchange/internal/core.Version=<v>".
var Version = "dev"

// Config is the content of <config dir>/config.json. Empty fields mean "use
// the default".
type Config struct {
	Host        string   `json:"host"`
	ShareRoot   string   `json:"share_root"`
	ClaudeDir   string   `json:"claude_dir"`
	ClaudeJSON  string   `json:"claude_json"`
	ScratchDirs []string `json:"scratch_dirs"`
	// Remote is the server this host syncs with, nil without one.
	Remote *RemoteConfig `json:"remote,omitempty"`
	// SelfUpdate set to false keeps the program and the skill of this host as
	// they are when the exchange has other ones.
	SelfUpdate *bool `json:"self_update,omitempty"`
}

// UpdatesItself reports whether this host takes the program on the exchange.
func (c Config) UpdatesItself() bool { return c.SelfUpdate == nil || *c.SelfUpdate }

// Env is the resolved environment of one claude-exchange invocation.
type Env struct {
	Host string // this host's name, [a-z0-9-]+
	// HostIsDefault is true when neither the config nor CLAUDE_EXCHANGE_HOST names the
	// host, so Host is only the name of the operating system.
	HostIsDefault bool
	OS            string // "linux" or "windows"
	Home          string // the user's home (CLAUDE_EXCHANGE_HOME when set)
	ConfigDir     string
	StateDir      string
	LocalBin      string // full path of the local claude-exchange binary
	LocalBinW     string // Windows only: the -H=windowsgui twin claude-exchangew.exe; "" elsewhere
	// FormerBins are the paths of the program and its windowless twin before
	// they were called claude-exchange, in the order of LocalBin and LocalBinW.
	// Sessions that were open during the update still use them.
	FormerBins []string
	ClaudeDir  string
	ClaudeJSON string
	// ScratchDirs are the session scratch folders that are mirrored.
	ScratchDirs []string
	// ShareRoot is the directory holding .cx-root, "" when unavailable.
	ShareRoot string
	// ShareErr explains why ShareRoot is empty; it wraps ErrShareUnavailable.
	ShareErr error
	// Config is the config file as read (or as it will be saved).
	Config Config
	// Remote is the server in use; HasRemote reports whether there is one.
	Remote Remote
	// RemoteErr says why the configured server cannot be used.
	RemoteErr error
	// ClaudeFromVar is true when ClaudeDir (and the default ClaudeJSON) came
	// from CLAUDE_CONFIG_DIR. Only processes started from a shell that sets
	// it see it, so install records the paths in the config.
	ClaudeFromVar bool
	// Isolated is true when CLAUDE_EXCHANGE_HOME is set: no default path then points at
	// the real home, and mounted partitions are not scanned for a share.
	Isolated bool

	fixedNow time.Time

	shared *sharedCache // see Shared; copies of an Env use the same one
}

var hostRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// ValidHost reports whether name is a usable host name.
func ValidHost(name string) bool {
	return len(name) <= 64 && hostRe.MatchString(name)
}

// Load resolves the environment: defaults, then the config file, then the
// CLAUDE_EXCHANGE_* overrides, then share discovery. A missing share is not an error; it
// is recorded in ShareErr.
func Load() (*Env, error) { return LoadWithin(ShareWait) }

// Paths resolves only where this host keeps its things: home, config, state and
// program. It reads no config and does not look at the exchange.
func Paths() (*Env, error) {
	e := &Env{OS: runtime.GOOS, shared: &sharedCache{}}
	if err := e.findHome(); err != nil {
		return nil, err
	}
	d := defaultDirs(e.Home, e.Isolated)
	e.ConfigDir = firstNonEmpty(os.Getenv("CLAUDE_EXCHANGE_CONFIG_DIR"), d.config)
	e.StateDir = firstNonEmpty(os.Getenv("CLAUDE_EXCHANGE_STATE_DIR"), d.state)
	e.LocalBin, e.LocalBinW, e.FormerBins = d.bin, d.binW, d.former
	return e, nil
}

// LoadWithin is Load with another limit for the first look at the share.
func LoadWithin(wait time.Duration) (*Env, error) {
	e, err := Paths()
	if err != nil {
		return nil, err
	}
	d := defaultDirs(e.Home, e.Isolated)

	cfg, err := readConfig(e.ConfigPath())
	if err != nil {
		return nil, err
	}
	e.Config = cfg

	e.Host = firstNonEmpty(os.Getenv("CLAUDE_EXCHANGE_HOST"), cfg.Host)
	if e.Host == "" {
		e.Host, e.HostIsDefault = defaultHostName(), true
	}
	if !ValidHost(e.Host) {
		return nil, fmt.Errorf("host name %q is not valid: use lower-case letters, digits and '-' only (set it in %s or with CLAUDE_EXCHANGE_HOST)", e.Host, e.ConfigPath())
	}

	claudeConfigDir := ""
	if !e.Isolated {
		claudeConfigDir = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	e.ClaudeDir = firstNonEmpty(os.Getenv("CLAUDE_EXCHANGE_CLAUDE_DIR"), cfg.ClaudeDir, claudeConfigDir, filepath.Join(e.Home, ".claude"))
	e.ClaudeFromVar = claudeConfigDir != "" && os.Getenv("CLAUDE_EXCHANGE_CLAUDE_DIR") == "" && cfg.ClaudeDir == ""
	defaultJSON := filepath.Join(e.Home, ".claude.json")
	if claudeConfigDir != "" {
		defaultJSON = filepath.Join(claudeConfigDir, ".claude.json")
	}
	e.ClaudeJSON = firstNonEmpty(os.Getenv("CLAUDE_EXCHANGE_CLAUDE_JSON"), cfg.ClaudeJSON, defaultJSON)

	switch {
	case os.Getenv("CLAUDE_EXCHANGE_SCRATCH") != "":
		for _, p := range filepath.SplitList(os.Getenv("CLAUDE_EXCHANGE_SCRATCH")) {
			if p != "" {
				e.ScratchDirs = append(e.ScratchDirs, p)
			}
		}
	case len(cfg.ScratchDirs) > 0:
		e.ScratchDirs = append([]string(nil), cfg.ScratchDirs...)
	default:
		e.ScratchDirs = []string{d.scratch}
	}

	if s := os.Getenv("CLAUDE_EXCHANGE_NOW"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return nil, fmt.Errorf("CLAUDE_EXCHANGE_NOW=%q is not an RFC3339 time such as 2026-12-19T10:00:00Z", s)
		}
		e.fixedNow = t
	}

	e.ResolveRemote()
	e.findShare(wait)
	return e, nil
}

// formerVarNames are the variables that versions before 1.4.0 read, without
// CX_ in front. Other programs have variables with CX_ too.
var formerVarNames = []string{"HOME", "CONFIG_DIR", "STATE_DIR", "HOST", "CLAUDE_DIR", "CLAUDE_JSON", "SCRATCH", "SHARE", "NOW"}

// PresentVar is the present name of a variable that versions before 1.4.0 read.
func PresentVar(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, "CX_")
	return "CLAUDE_EXCHANGE_" + rest, ok && slices.Contains(formerVarNames, rest)
}

// FormerVars are the variables of that kind that are set here while the present
// one is not.
func FormerVars() []string {
	var out []string
	for _, n := range formerVarNames {
		if os.Getenv("CX_"+n) != "" && os.Getenv("CLAUDE_EXCHANGE_"+n) == "" {
			out = append(out, "CX_"+n)
		}
	}
	return out
}

// findHome fills Home and Isolated.
func (e *Env) findHome() error {
	if h := os.Getenv("CLAUDE_EXCHANGE_HOME"); h != "" {
		e.Home, e.Isolated = filepath.Clean(h), true
		return nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("cannot find your home directory (%v); set CLAUDE_EXCHANGE_HOME", err)
	}
	e.Home = h
	return nil
}

// Successor is the installed program that took the place of exe, when exe is
// one of the former programs of this host, else "". It reads no config and
// does not look at the exchange.
func Successor(exe string) string {
	e, err := Paths()
	if err != nil {
		return ""
	}
	return e.Successor(exe)
}

// Successor is the present path of the former program exe of this host, "" when
// exe is none.
func (e *Env) Successor(exe string) string {
	at, err := os.Stat(exe)
	if err != nil {
		return ""
	}
	for i, former := range e.FormerBins {
		if st, err := os.Stat(former); err == nil && os.SameFile(at, st) {
			return []string{e.LocalBin, e.LocalBinW}[i]
		}
	}
	return ""
}

// FindShareAgain looks for the share as Load does. The installer calls it after
// it changed e.Config.
func (e *Env) FindShareAgain() { e.findShare(ShareWait) }

// findShare fills ShareRoot and ShareErr.
func (e *Env) findShare(wait time.Duration) {
	configured, accept := e.Config.ShareRoot, e.acceptFound
	if e.Isolated {
		accept = nil
	}
	if e.usesLocalCopy() {
		configured, accept = e.LocalCopy(), nil
	}
	override := os.Getenv("CLAUDE_EXCHANGE_SHARE")
	e.ShareRoot, e.ShareErr = FindShare(override, configured, accept, wait)
	var found *ShareError
	if errors.As(e.ShareErr, &found) && found.Found != "" && e.neverSetUp() {
		e.ShareErr = notJoined(found.Found)
		return
	}
	if e.LocalCopyMissing() {
		var se *ShareError
		if !errors.As(e.ShareErr, &se) || !se.NoAnswer {
			e.ShareErr = &ShareError{Reason: fmt.Sprintf("there is no local copy in %s yet; claude-exchange sync fetches it from the server", configured)}
		}
		return
	}
	if e.ShareRoot == "" || override != "" || !e.HasRemote() || e.ShareRoot == absClean(configured) {
		return
	}
	// The scan found another folder than the configured one: the same
	// partition under a new name, or another exchange. Only a folder that was
	// synced with this server before may be synced with it, or two exchanges
	// would be merged.
	if !Exists(RemoteStatePath(e.ShareRoot, e.Remote.Target)) {
		e.ShareErr = &ShareError{Reason: fmt.Sprintf("%s is not mounted; the exchange in %s was never synced with %s, so it is not used", configured, e.ShareRoot, e.Remote.Target)}
		e.ShareRoot = ""
	}
}

// acceptFound reports whether an exchange that the scan found may be used. It
// can be on any drive that was plugged in, and this host would write all its
// data there and run the program that is on it. So a host that has an exchange
// takes only one that holds its own mirror: the same partition in another
// place. A host that nobody set up takes none: it would write into the exchange
// of whoever has one here, a second home folder too. Only install joins it.
func (e *Env) acceptFound(root string) bool {
	if e.neverSetUp() {
		return false
	}
	if e.Config.ShareRoot == "" && len(OwnMirrorIDs(e.StateDir)) == 0 {
		return true // its config leaves the place to the scan
	}
	return OwnsMirror(e.StateDir, filepath.Join(root, "hosts", e.Host))
}

// neverSetUp reports whether this host has neither a config nor a mirror that
// it remembers.
func (e *Env) neverSetUp() bool {
	return !Exists(e.ConfigPath()) && len(OwnMirrorIDs(e.StateDir)) == 0
}

// FoundShare is the exchange that install may join on a host that is not set up
// yet, "" when there is none.
func (e *Env) FoundShare() string {
	var se *ShareError
	if errors.As(e.ShareErr, &se) && se.NotSetUp {
		return se.Found
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Programs are all paths our program has or had on this host.
func (e *Env) Programs() []string {
	return append([]string{e.LocalBin, e.LocalBinW}, e.FormerBins...)
}

// ConfigPath is the path of config.json.
func (e *Env) ConfigPath() string {
	return filepath.Join(e.ConfigDir, "config.json")
}

func readConfig(path string) (Config, error) {
	var cfg Config
	data, err := ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("cannot read the config file %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("the config file %s is not valid JSON (%v); fix or delete it and run claude-exchange install again", path, err)
	}
	return cfg, nil
}

// SaveConfig writes e.Config to config.json. Empty Host and ShareRoot are
// filled from e.Host and e.ShareRoot so a fresh install records what it
// resolved. Empty claude_dir / claude_json are filled too when they came
// from CLAUDE_CONFIG_DIR, which timers and scheduled tasks do not see; the
// other empty fields stay empty and keep meaning "default", and so does
// share_root when the exchange is the local copy of a server.
func (e *Env) SaveConfig() error {
	cfg := e.Config
	if cfg.Host == "" {
		cfg.Host = e.Host
	}
	if cfg.ShareRoot == "" && !(cfg.Remote != nil && e.IsLocalCopy()) {
		cfg.ShareRoot = e.ShareRoot
	}
	if e.ClaudeFromVar {
		if cfg.ClaudeDir == "" {
			cfg.ClaudeDir = e.ClaudeDir
		}
		if cfg.ClaudeJSON == "" && os.Getenv("CLAUDE_EXCHANGE_CLAUDE_JSON") == "" {
			cfg.ClaudeJSON = e.ClaudeJSON
		}
	}
	if cfg.ScratchDirs == nil {
		cfg.ScratchDirs = []string{}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode the config: %w", err)
	}
	if err := AtomicWrite(e.ConfigPath(), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("cannot save the config: %w", err)
	}
	e.Config = cfg
	return nil
}

// Now returns the current time, or the fixed CLAUDE_EXCHANGE_NOW time.
func (e *Env) Now() time.Time {
	if !e.fixedNow.IsZero() {
		return e.fixedNow
	}
	return time.Now()
}

// RequireShare returns nil when the share is available, else an error
// wrapping ErrShareUnavailable with a one-line reason.
func (e *Env) RequireShare() error {
	if e.ShareRoot != "" {
		return nil
	}
	if e.ShareErr != nil {
		return e.ShareErr
	}
	return &ShareError{Reason: "no exchange is configured"}
}

// SharePath joins elem onto the share root ("" when the share is missing).
func (e *Env) SharePath(elem ...string) string {
	if e.ShareRoot == "" {
		return ""
	}
	return filepath.Join(append([]string{e.ShareRoot}, elem...)...)
}

// HostDir is <share>/hosts/<host>.
func (e *Env) HostDir(host string) string {
	return e.SharePath("hosts", host)
}

// CannotWrite is the error of a write to the exchange that failed with err.
func CannotWrite(what string, err error) *ShareError {
	why := "it may be mounted read-only"
	if IsNoSpace(err) {
		why = "its disk is full"
	}
	return &ShareError{Reason: fmt.Sprintf("%s (%v); %s", what, err, why)}
}

// ShareWritable checks that this host can write to its own area of the share
// by creating and removing a temporary file in hosts/<host>/.
func (e *Env) ShareWritable() error {
	if err := e.RequireShare(); err != nil {
		return err
	}
	dir := e.HostDir(e.Host)
	if err := MkdirShare(dir); err != nil {
		return CannotWrite("cannot create "+dir, err)
	}
	f, err := os.CreateTemp(dir, ".cx-write-test-*.tmp")
	if err != nil {
		return CannotWrite("cannot write in "+dir, err)
	}
	name := f.Name()
	f.Close()
	if err := os.Remove(name); err != nil {
		return &ShareError{Reason: fmt.Sprintf("cannot delete files in %s (%v)", dir, err)}
	}
	return nil
}

// ClaudeDirOf is the Claude dir of host: the live one for this host, the
// mirror on the share for the others.
func (e *Env) ClaudeDirOf(host string) string {
	if host == e.Host {
		return e.ClaudeDir
	}
	return filepath.Join(e.HostDir(host), "claude")
}

// ClaudeJSONOf is the .claude.json of host: the live one for this host, the
// filtered copy on the share for the others.
func (e *Env) ClaudeJSONOf(host string) string {
	if host == e.Host {
		return e.ClaudeJSON
	}
	return filepath.Join(e.HostDir(host), "claude.json")
}

// Hosts lists every directory under <share>/hosts, sorted by name, with its
// host.json when present. A missing or broken host.json leaves only Host set.
func (e *Env) Hosts() ([]HostInfo, error) {
	if err := e.RequireShare(); err != nil {
		return nil, err
	}
	dir := e.SharePath("hosts")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list the hosts on the exchange: %w", err)
	}
	var hosts []HostInfo
	for _, ent := range entries {
		name := ent.Name()
		if !ent.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := ReadHostInfo(filepath.Join(dir, name, "host.json"))
		if err != nil {
			info = HostInfo{}
		}
		info.Host = name
		hosts = append(hosts, info)
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Host < hosts[j].Host })
	return hosts, nil
}

// OtherHosts is Hosts without this host.
func (e *Env) OtherHosts() ([]HostInfo, error) {
	all, err := e.Hosts()
	if err != nil {
		return nil, err
	}
	others := all[:0]
	for _, h := range all {
		if h.Host != e.Host {
			others = append(others, h)
		}
	}
	return others, nil
}

// LocalHostInfo describes this host for host.json. LastSync and LastChange
// are left for the caller.
func (e *Env) LocalHostInfo() HostInfo {
	hostname, _ := os.Hostname()
	return HostInfo{
		Host:      e.Host,
		OS:        e.OS,
		OSPretty:  osPretty(),
		Hostname:  hostname,
		User:      currentUser(),
		Home:      e.Home,
		ClaudeDir: e.ClaudeDir,
		CxVersion: Version,
	}
}

// HostCandidates are the names for a host that has none yet, in the order in
// which they are tried (DESIGN §1): the operating system, then with the
// computer's name behind it, then the computer's name alone.
func (e *Env) HostCandidates() []string {
	computer, _ := os.Hostname()
	return hostCandidates(defaultHostName(), computer)
}

func hostCandidates(system, computer string) []string {
	out := []string{system}
	computer, _, _ = strings.Cut(computer, ".")
	computer = sanitizeHost(computer)
	for _, name := range []string{system + "-" + computer, computer} {
		if computer == "" || slices.Contains(out, name) || !ValidHost(name) {
			continue
		}
		out = append(out, name)
	}
	return out
}

func currentUser() string {
	for _, k := range []string{"USER", "USERNAME"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// sanitizeHost turns an arbitrary id (os-release ID) into a valid host name.
func sanitizeHost(s string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('-')
		}
	}
	return strings.Trim(sb.String(), "-")
}
