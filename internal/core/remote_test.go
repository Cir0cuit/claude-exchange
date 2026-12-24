package core

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseTarget(t *testing.T) {
	good := map[string]Target{
		"nas:/share/claude-exchange":    {Host: "nas", Path: "/share/claude-exchange"},
		"alex@nas:exchange":             {User: "alex", Host: "nas", Path: "exchange"},
		"alex@192.0.2.7:my files/x/":    {User: "alex", Host: "192.0.2.7", Path: "my files/x"},
		"[2001:db8::1]:/x":              {Host: "2001:db8::1", Path: "/x"},
		"alex@[fe80::1%eth0]:x":         {User: "alex", Host: "fe80::1%eth0", Path: "x"},
		"nas:/data/@home/alex+sam/a//b": {Host: "nas", Path: "/data/@home/alex+sam/a/b"},
	}
	for in, want := range good {
		got, err := ParseTarget(in)
		if err != nil || got != want {
			t.Errorf("ParseTarget(%q) = %+v, %v; want %+v", in, got, err, want)
			continue
		}
		if again, err := ParseTarget(got.String()); err != nil || again != got {
			t.Errorf("%q does not parse back: %+v, %v", got.String(), again, err)
		}
	}
	for _, in := range []string{
		"", "nas", "nas:", ":/x", "@nas:/x", "-oProxyCommand=x:/x", "-l@nas:/x", "nas:-x", "nas:/", "nas:.", "nas:/a/../b", "nas:..",
		"nas:/a;rm", "nas:/a$(x)", "nas:/a'b", "nas:/a\nb", "nas: /x", "nas:/x ", "nas:~/x", `C:\x`, "C:/x", "ssh://nas/x",
		"[::1]/x", "[::1:/x", "[nas]:/x", "na s:/x", "alex@-nas:/x", "al ex@nas:/x",
	} {
		if got, err := ParseTarget(in); err == nil {
			t.Errorf("ParseTarget(%q) = %+v, want an error", in, got)
		}
	}
}

// loadIn loads an environment with everything below home.
func loadIn(t *testing.T, home, config string) *Env {
	t.Helper()
	for _, v := range []string{"CLAUDE_EXCHANGE_CONFIG_DIR", "CLAUDE_EXCHANGE_STATE_DIR", "CLAUDE_EXCHANGE_SHARE", "CLAUDE_EXCHANGE_HOST"} {
		t.Setenv(v, "")
	}
	t.Setenv("CLAUDE_EXCHANGE_HOME", home)
	e, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(e.ConfigPath(), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if e, err = Load(); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestLoadRemote(t *testing.T) {
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "")
	t.Setenv("CLAUDE_EXCHANGE_SSH_CONFIG", "")
	home := t.TempDir()
	e := loadIn(t, home, `{"host": "fedora"}`)
	if e.HasRemote() || e.RemoteErr != nil || e.Config.Remote != nil {
		t.Errorf("a config without remote: %+v, %v", e.Remote, e.RemoteErr)
	}
	e = loadIn(t, home, `{"host": "fedora", "remote": {"target": "nas:/x", "skip_on_pull": ["scratch/"]}}`)
	want := Remote{Target: Target{Host: "nas", Path: "/x"}, Method: MethodAuto, SkipOnPull: []string{"scratch"}}
	if !reflect.DeepEqual(e.Remote, want) || e.RemoteErr != nil {
		t.Errorf("remote = %+v, %v", e.Remote, e.RemoteErr)
	}

	// The local copy: missing, made, used, and not written to the config.
	if e.ShareRoot != "" || !strings.Contains(ShareReason(e.ShareErr), e.LocalCopy()) {
		t.Errorf("share = %q, %v", e.ShareRoot, e.ShareErr)
	}
	if err := e.EnsureLocalCopy(); err != nil || e.ShareRoot != e.LocalCopy() || !IsShareRoot(e.ShareRoot) {
		t.Fatalf("EnsureLocalCopy = %v, %q", err, e.ShareRoot)
	}
	if err := e.SaveConfig(); err != nil {
		t.Fatal(err)
	}
	if e, _ = Load(); e.ShareRoot != e.LocalCopy() || e.Config.ShareRoot != "" || e.Config.Remote == nil {
		t.Errorf("after SaveConfig: %q, %+v", e.ShareRoot, e.Config)
	}
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "off")
	if e, _ = Load(); e.HasRemote() || e.ShareRoot != e.LocalCopy() {
		t.Errorf("CLAUDE_EXCHANGE_REMOTE=off: %+v, %q", e.Remote, e.ShareRoot)
	}
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "alex@other:y")
	t.Setenv("CLAUDE_EXCHANGE_SSH_CONFIG", "/conf")
	if e, _ = Load(); e.Remote.Target.String() != "alex@other:y" || e.Remote.SSHConfig != "/conf" || e.Remote.SkipOnPull == nil {
		t.Errorf("CLAUDE_EXCHANGE_REMOTE: %+v", e.Remote)
	}
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "")

	for _, bad := range []string{`{"target": "nas"}`, `{"target": "nas:/x", "method": "ftp"}`, `{"target": "nas:/x", "skip_on_pull": ["a/b"]}`,
		`{"target": "nas:/x", "skip_on_pull": ["../x"]}`} {
		if e := loadIn(t, home, `{"host": "fedora", "remote": `+bad+`}`); e.HasRemote() || e.RemoteErr == nil {
			t.Errorf("%s: %+v, %v", bad, e.Remote, e.RemoteErr)
		}
	}
}

// A configured folder that is missing may only be a disk that is not mounted.
func TestLocalCopyIsNotMadeElsewhere(t *testing.T) {
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "")
	home := t.TempDir()
	share := filepath.Join(home, "mnt", "claude-exchange")
	e := loadIn(t, home, `{"host": "fedora", "share_root": "`+filepath.ToSlash(share)+`", "remote": {"target": "nas:/x"}}`)
	if err := e.EnsureLocalCopy(); err == nil || Exists(share) || Exists(e.LocalCopy()) {
		t.Errorf("EnsureLocalCopy = %v", err)
	}
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, MarkerFile), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if e, _ = Load(); e.ShareRoot != share {
		t.Errorf("share = %q, %v", e.ShareRoot, e.ShareErr)
	}
}
