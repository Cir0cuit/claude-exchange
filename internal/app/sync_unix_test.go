//go:build !windows

package app

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// serverFixture is a host with an exchange on the server "nas": an ssh and an
// scp on PATH that run on this computer. mode is a file; while it holds "down"
// nothing answers, with "hang" the server says nothing.
func serverFixture(t *testing.T) (f *fixture, root, mode string) {
	t.Helper()
	f = newFixture(t, true)
	dir := t.TempDir()
	root, mode = filepath.Join(t.TempDir(), "claude-exchange"), filepath.Join(dir, "mode")
	head := `#!/bin/sh
PATH="` + dir + `/server:/usr/bin:/bin"
echo "$0" >>"` + dir + `/calls"
read -r m <"` + mode + `"
case $m in
down) echo "ssh: connect to host nas port 22: Connection refused" >&2; exit 255 ;;
hang) exec sleep 60 ;;
esac
while [ "$1" != -- ]; do shift; done
shift
`
	write(t, filepath.Join(dir, "ssh"), head+"shift\nexec \"$@\"\n")
	write(t, filepath.Join(dir, "scp"), head+"exec cp -r -p -- \"${1#nas:}\" \"${2#nas:}\"\n")
	write(t, filepath.Join(dir, "server", "sync"), "#!/bin/sh\n")
	for _, p := range []string{"ssh", "scp", "server/sync"} {
		if err := os.Chmod(filepath.Join(dir, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, mode, "up\n")
	write(t, filepath.Join(root, core.MarkerFile), "1")
	t.Setenv("PATH", dir)
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "nas:"+root)
	t.Setenv("CLAUDE_EXCHANGE_SSH_CONFIG", "")
	return f, root, mode
}

func TestSyncWithServer(t *testing.T) {
	f, root, mode := serverFixture(t)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules\n")
	write(t, filepath.Join(f.share, "memory", "a.md"), "a\n")
	host := f.env().Host

	out, err := Call(f.env(), "sync", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantContains(t, out, "Synced "+host, "- server nas: sent ")
	if !core.Exists(filepath.Join(root, "memory", "a.md")) || !core.Exists(filepath.Join(root, "hosts", host, ".mirror-id")) {
		t.Errorf("the server has nothing:\n%s", out)
	}
	status := func() string {
		t.Helper()
		s, err := Call(f.env(), "status", nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	wantContains(t, status(), "Server nas:"+root+": last sync ", " with scp.")

	// The server is gone: the local part works, and what waits is counted.
	write(t, mode, "down\n")
	write(t, filepath.Join(f.share, "memory", "b.md"), "b\n")
	out, err = Sync(f.env(), CLIArgs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantContains(t, out, "Synced "+host, "server nas not reachable", "1 change waits here")
	wantContains(t, status(), "Problem at the last try: server nas not reachable", "1 change waits here")

	// local never connects.
	calls := filepath.Join(filepath.Dir(mode), "calls")
	before, _ := os.ReadFile(calls)
	if out, err = Call(f.env(), "sync", map[string]any{"local": true}); err != nil || strings.Contains(out, "server") {
		t.Errorf("local: %v\n%s", err, out)
	}
	if after, _ := os.ReadFile(calls); len(after) != len(before) {
		t.Error("a local sync started ssh")
	}

	// Another sync has the server part: this one mirrors, waits, and sends
	// what came too late for the other.
	write(t, mode, "up\n")
	unlock, err := core.Lock(f.env().StateDir, "remote")
	if err != nil {
		t.Fatal(err)
	}
	mirrored := make(chan struct{})
	go func() { <-mirrored; time.Sleep(200 * time.Millisecond); unlock() }()
	run := func() error {
		_, err := mirror.Run(f.env(), mirror.Options{})
		close(mirrored)
		return err
	}
	res, err := syncBoth(f.env(), run, false, syncMode{again: 20 * time.Second})
	if err != nil || res.Busy || res.Err != nil || !core.Exists(filepath.Join(root, "memory", "b.md")) {
		t.Errorf("after another sync: %+v, %v", res, err)
	}
	if s := status(); strings.Contains(s, "Problem") {
		t.Errorf("status:\n%s", s)
	}

	// A conflict is listed until it is settled.
	write(t, filepath.Join(f.share, ".conflicts", "memory", "a.md.server.20260102-030405"), "other\n")
	if _, err := Call(f.env(), "sync", nil); err != nil {
		t.Fatal(err)
	}
	wantContains(t, status(), "1 file was changed on two hosts at once", "- changed on two hosts: memory/a.md; the other version: ")
}

// A package that is later than the copy here and earlier than the server does
// not claim to have brought its version anywhere.
func TestSyncPackageAndLaterServer(t *testing.T) {
	f, root, mode := serverFixture(t)
	release := func(dir, version string) (list string) {
		for _, name := range []string{"VERSION", "skill/claude-exchange/SKILL.md", "claude-exchange-linux-amd64", "claude-exchange-linux-arm64", "claude-exchange-windows-amd64.exe", "claude-exchangew-windows-amd64.exe"} {
			write(t, filepath.Join(dir, name), version+"\n")
			sum := sha256.Sum256([]byte(version + "\n"))
			list += "claude_exchange/release/" + name + ",sha256=" + base64.RawURLEncoding.EncodeToString(sum[:]) + ",6\n"
		}
		return list
	}
	exchange := func(dir, version string) {
		release(filepath.Join(dir, "bin"), version)
		write(t, filepath.Join(dir, "skill", "VERSION"), version+"\n")
		write(t, filepath.Join(dir, "skill", "claude-exchange", "SKILL.md"), version+"\n")
	}
	site := filepath.Join(f.env().Home, ".local", "share", "uv", "tools", "claude-exchange", "lib", "python3.13", "site-packages")
	list := release(filepath.Join(site, "claude_exchange", "release"), "3.1.0")
	write(t, filepath.Join(site, "claude_exchange-3.1.0.dist-info", "RECORD"), list)
	run := func() string {
		t.Helper()
		exchange(f.share, "3.0.0")
		_ = os.Remove(filepath.Join(f.share, ".highest-version"))
		out, err := Sync(f.env(), CLIArgs{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	has := func(dir, want string) {
		t.Helper()
		if got, _ := os.ReadFile(filepath.Join(dir, "bin", "VERSION")); string(got) != want+"\n" {
			t.Errorf("%s has %q, not %s", dir, got, want)
		}
	}
	exchange(root, "3.2.0")
	if out := run(); strings.Contains(out, "3.1.0") {
		t.Errorf("a later server:\n%s", out)
	}
	has(f.share, "3.2.0")
	write(t, mode, "down\n")
	wantContains(t, run(), "Put claude-exchange 3.1.0 from the package on this computer into the exchange here; the server gets it when")
	write(t, mode, "up\n")
	exchange(root, "3.0.0")
	wantContains(t, run(), "Put claude-exchange 3.1.0 on the exchange, from the package on this computer; every host updates itself.")
	has(root, "3.1.0")
}

// At logout there is little time. A server that accepts the connection and
// then says nothing must not cost the mirror run.
func TestSyncWithSilentServer(t *testing.T) {
	f, _, mode := serverFixture(t)
	write(t, mode, "hang\n")
	ran := false
	start := time.Now()
	res, err := syncBoth(f.env(), func() error { ran = true; return nil }, false, syncMode{limit: time.Minute, deadline: start.Add(1500 * time.Millisecond), again: time.Minute})
	if took := time.Since(start); err != nil || !ran || res.Err == nil || took > 10*time.Second {
		t.Errorf("mirror run %v, %+v, %v after %v", ran, res, err, took)
	}
}

// Without a server nothing changes: no ssh, and a missing exchange is an error.
func TestSyncWithoutServer(t *testing.T) {
	f, _, mode := serverFixture(t)
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "")
	out, err := Call(f.env(), "sync", nil)
	if err != nil || strings.Contains(out, "server") {
		t.Errorf("%v\n%s", err, out)
	}
	if core.Exists(filepath.Join(filepath.Dir(mode), "calls")) {
		t.Error("ssh was started")
	}
	t.Setenv("CLAUDE_EXCHANGE_SHARE", filepath.Join(t.TempDir(), "none"))
	if _, err := Call(f.env(), "sync", nil); !errors.Is(err, core.ErrShareUnavailable) {
		t.Errorf("missing exchange: %v", err)
	}

	// A server address that cannot be used stops only the server part.
	t.Setenv("CLAUDE_EXCHANGE_SHARE", f.share)
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "nas")
	out, err = Call(f.env(), "sync", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantContains(t, out, "Synced ", "the server address \"nas\" cannot be used")
}

// The schema of sync names local, which the command line takes too.
func TestSyncLocalOption(t *testing.T) {
	c, err := ParseCLI("sync", []string{"--local", "--quiet"})
	if err != nil || c.Args["local"] != true || !c.Quiet {
		data, _ := json.Marshal(c)
		t.Errorf("%s, %v", data, err)
	}
}
