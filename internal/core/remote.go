package core

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// RemoteConfig is the "remote" object of config.json: the server this host
// syncs its exchange with (DESIGN §12). A config without it never uses ssh.
type RemoteConfig struct {
	// Target is [user@]host:path, with host as ssh takes it.
	Target string `json:"target"`
	// Method is "auto" (also when empty), "rsync" or "scp".
	Method string `json:"method"`
	// SkipOnPull are first-level folders of a host mirror that are not
	// fetched from other hosts, for example "scratch".
	SkipOnPull []string `json:"skip_on_pull"`
}

// The transfer methods of RemoteConfig.Method.
const (
	MethodAuto  = "auto"
	MethodRsync = "rsync"
	MethodScp   = "scp"
)

// Remote is the resolved server of one claude-exchange invocation.
type Remote struct {
	Target     Target
	Method     string
	SkipOnPull []string
	// SSHConfig is an ssh config file to use instead of the user's own
	// (CLAUDE_EXCHANGE_SSH_CONFIG, for tests).
	SSHConfig string
}

// Target is a parsed [user@]host:path.
type Target struct {
	User string
	Host string // without brackets
	Path string // absolute, or relative to the login folder
}

var (
	remoteNameRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]*$`)
	remoteIPv6Re = regexp.MustCompile(`^[0-9A-Fa-f:.]+(%[A-Za-z0-9._-]+)?$`)
	remotePathRe = regexp.MustCompile(`^[A-Za-z0-9._/+@ -]+$`)
	remoteSkipRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
)

// ParseTarget parses [user@]host:path. The characters are limited, because
// the parts end up in the arguments of ssh, scp and rsync and in the shell of
// the server.
func ParseTarget(s string) (Target, error) {
	var t Target
	bad := func(format string, args ...any) (Target, error) {
		return Target{}, fmt.Errorf("the server address %q cannot be used: %s", s, fmt.Sprintf(format, args...))
	}
	rest := s
	if strings.Contains(s, "://") {
		return bad("write it as host:folder, for example nas:/share/claude-exchange")
	}
	// The user ends at the first @ before the host; a path may hold one too.
	if i := strings.IndexAny(rest, "@:["); i >= 0 && rest[i] == '@' {
		t.User, rest = rest[:i], rest[i+1:]
		if !remoteNameRe.MatchString(t.User) {
			return bad("the user name may hold only letters, digits and . _ -")
		}
	}
	if after, ok := strings.CutPrefix(rest, "["); ok {
		host, tail, found := strings.Cut(after, "]")
		if !found || !strings.HasPrefix(tail, ":") {
			return bad("an IPv6 address is written as [address]:folder")
		}
		if !remoteIPv6Re.MatchString(host) || !strings.Contains(host, ":") {
			return bad("%q is not an IPv6 address", host)
		}
		t.Host, t.Path = host, tail[1:]
	} else {
		host, p, found := strings.Cut(rest, ":")
		if !found {
			return bad("it needs a host and a folder, for example nas:/share/claude-exchange")
		}
		if !remoteNameRe.MatchString(host) {
			return bad("the host name may hold only letters, digits and . _ -")
		}
		if len(host) == 1 {
			return bad("%s: looks like a Windows drive; name the server and the folder on it, for example nas:/share/claude-exchange", host)
		}
		t.Host, t.Path = host, p
	}
	switch {
	case t.Path == "":
		return bad("the folder on the server is missing, for example nas:/share/claude-exchange")
	case strings.HasPrefix(t.Path, "-"):
		return bad("the folder must not start with -")
	case !remotePathRe.MatchString(t.Path):
		return bad("the folder may hold only letters, digits, spaces and . _ / + @ -")
	case strings.TrimSpace(t.Path) != t.Path:
		return bad("the folder must not start or end with a space")
	case slices.Contains(strings.Split(t.Path, "/"), ".."):
		return bad("the folder must not contain ..")
	}
	t.Path = path.Clean(t.Path)
	if t.Path == "/" || t.Path == "." {
		return bad("name a folder of its own for the exchange, for example nas:/share/claude-exchange")
	}
	return t, nil
}

// String is the address as it is written in the config.
func (t Target) String() string {
	if t.Host == "" {
		return ""
	}
	host := t.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if t.User != "" {
		host = t.User + "@" + host
	}
	return host + ":" + t.Path
}

// Login is [user@]host as ssh takes it.
func (t Target) Login() string {
	if t.User != "" {
		return t.User + "@" + t.Host
	}
	return t.Host
}

// LocalCopy is the folder that holds the exchange of a host that has a server
// and no share_root.
func (e *Env) LocalCopy() string {
	return absClean(filepath.Join(e.StateDir, "exchange"))
}

// IsLocalCopy reports whether the exchange in use is LocalCopy.
func (e *Env) IsLocalCopy() bool { return e.ShareRoot == e.LocalCopy() }

// LocalCopyMissing reports whether this host works on LocalCopy and has none:
// the next sync makes it, see EnsureLocalCopy.
func (e *Env) LocalCopyMissing() bool {
	return e.ShareRoot == "" && e.usesLocalCopy() && os.Getenv("CLAUDE_EXCHANGE_SHARE") == ""
}

// HasRemote reports whether this host syncs with a server.
func (e *Env) HasRemote() bool { return e.Remote.Target.Host != "" }

// RemoteStatePath is the file in the exchange at root that remembers the last
// sync with t. It lives in the exchange, because several operating systems
// can use one folder.
func RemoteStatePath(root string, t Target) string {
	return filepath.Join(root, RemoteStateDir, HashString(t.String())+".json")
}

// RemoteStateDir is the folder in the share root for RemoteStatePath. It is
// never transferred.
const RemoteStateDir = ".remote"

// remoteTarget is the address in use: CLAUDE_EXCHANGE_REMOTE, then the config; "off" in
// CLAUDE_EXCHANGE_REMOTE means none.
func remoteTarget(cfg Config) string {
	if v := strings.TrimSpace(os.Getenv("CLAUDE_EXCHANGE_REMOTE")); v != "" {
		if strings.EqualFold(v, "off") {
			return ""
		}
		return v
	}
	if cfg.Remote != nil {
		return cfg.Remote.Target
	}
	return ""
}

// ResolveRemote fills e.Remote and e.RemoteErr from the config and the
// CLAUDE_EXCHANGE_REMOTE and CLAUDE_EXCHANGE_SSH_CONFIG variables. Load calls it; install calls it
// again after it changed e.Config.
func (e *Env) ResolveRemote() {
	e.Remote, e.RemoteErr = Remote{}, nil
	target := remoteTarget(e.Config)
	if target == "" {
		return
	}
	t, err := ParseTarget(target)
	if err != nil {
		e.RemoteErr = err
		return
	}
	r := Remote{Target: t, Method: MethodAuto, SSHConfig: os.Getenv("CLAUDE_EXCHANGE_SSH_CONFIG")}
	if c := e.Config.Remote; c != nil {
		if r.Method, err = ParseMethod(c.Method); err != nil {
			e.RemoteErr = err
			return
		}
		for _, d := range c.SkipOnPull {
			if d = strings.TrimSuffix(d, "/"); !remoteSkipRe.MatchString(d) || d == "host.json" {
				e.RemoteErr = fmt.Errorf("the skip_on_pull entry %q is not a folder of a host mirror, such as scratch", d)
				return
			}
			r.SkipOnPull = append(r.SkipOnPull, d)
		}
	}
	e.Remote = r
}

// ParseMethod checks a transfer method; an empty one is MethodAuto.
func ParseMethod(m string) (string, error) {
	switch m = strings.ToLower(strings.TrimSpace(m)); m {
	case "":
		return MethodAuto, nil
	case MethodAuto, MethodRsync, MethodScp:
		return m, nil
	}
	return "", fmt.Errorf("the transfer method %q is not known; use auto, rsync or scp", m)
}

// usesLocalCopy reports whether the exchange of this host is LocalCopy: a
// server is configured, also when CLAUDE_EXCHANGE_REMOTE switches it off for this run, and
// no share_root.
func (e *Env) usesLocalCopy() bool {
	return e.Config.ShareRoot == "" && (remoteTarget(e.Config) != "" || (e.Config.Remote != nil && e.Config.Remote.Target != ""))
}

// EnsureLocalCopy makes sure that the exchange exists on this side: when this
// host works on LocalCopy and that is missing, it is created empty. Any other
// missing exchange stays an error, because its disk may just not be mounted.
func (e *Env) EnsureLocalCopy() error {
	if e.ShareRoot != "" {
		return nil
	}
	if !e.LocalCopyMissing() {
		return e.RequireShare()
	}
	root := e.LocalCopy()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return &ShareError{Reason: fmt.Sprintf("cannot create the local copy %s (%v)", root, err)}
	}
	// Transcripts and keys are in there; the folders below it get the
	// permissions of every exchange.
	if err := os.Chmod(root, 0o700); err != nil {
		return &ShareError{Reason: fmt.Sprintf("cannot protect the local copy %s (%v)", root, err)}
	}
	if !IsShareRoot(root) {
		if err := AtomicWrite(filepath.Join(root, MarkerFile), []byte("1"), 0o666); err != nil {
			return &ShareError{Reason: err.Error()}
		}
	}
	e.ShareRoot, e.ShareErr = root, nil
	return nil
}

// RenameOver renames from over to, both on one file system. On Windows it
// tries again for a moment while another program has the target open.
func RenameOver(from, to string) error {
	if st, err := os.Lstat(to); err == nil && st.IsDir() {
		return errors.New("a folder has that name")
	}
	return renameReplace(from, to)
}
