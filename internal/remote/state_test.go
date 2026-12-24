package remote

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Summary is what every session reads about the server.
func TestSummary(t *testing.T) {
	target, err := core.ParseTarget("nas:/share/claude-exchange")
	if err != nil {
		t.Fatal(err)
	}
	env := &core.Env{StateDir: t.TempDir(), ConfigDir: t.TempDir(), ShareRoot: t.TempDir()}
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.Local)
	check := func(name, want string) {
		t.Helper()
		if got := Summary(env); got != want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
	put := func(s Status) {
		t.Helper()
		s.Target = target.String()
		if err := writeStatus(env, s); err != nil {
			t.Fatal(err)
		}
	}
	check("no server", "")
	env.Remote = core.Remote{Target: target}
	check("new", "Server nas:/share/claude-exchange: not synced yet.")
	put(Status{LastSuccess: at})
	check("fine", "Server nas:/share/claude-exchange: last sync 2026-12-19 10:00.")
	put(Status{LastSuccess: at, LastError: "server nas refused the login", Fix: "test the key with: ssh nas", Waiting: 3})
	check("key", "Server nas:/share/claude-exchange: last sync 2026-12-19 10:00. Problem at the last try: server nas refused the login; test the key with: ssh nas; 3 changes wait here.")
	put(Status{LastError: "server nas not reachable"})
	check("never", "Server nas:/share/claude-exchange: not synced yet. Problem at the last try: server nas not reachable.")
	put(Status{LastSuccess: at, Waiting: 1, Conflicts: []string{".conflicts/memory/a.md.server.20260102-030405"}})
	check("conflict", "Server nas:/share/claude-exchange: last sync 2026-12-19 10:00. 1 change waits for the next sync."+
		" 1 file was changed on two hosts at once; the other version is in "+filepath.Join(env.ShareRoot, ".conflicts")+
		" (exchange_status lists them, the skill /exchange settles them).")
	env.Remote, env.RemoteErr = core.Remote{}, errors.New("the server address is wrong")
	if got := Summary(env); !strings.Contains(got, "is not used: the server address is wrong") {
		t.Errorf("wrong address: %q", got)
	}
}
