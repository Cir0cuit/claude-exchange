package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeShare(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ShareFolder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, MarkerFile), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFindShare(t *testing.T) {
	good := makeShare(t)
	empty := t.TempDir()
	tests := []struct {
		name             string
		override, config string
		want             string
		wantErr          bool
	}{
		{"override wins", good, empty, good, false},
		{"override without marker does not fall through", empty, good, "", true},
		{"config", "", good, good, false},
		{"config without marker", "", empty, "", true},
		{"nothing", "", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FindShare(tt.override, tt.config, nil, ShareWait)
			if got != tt.want || (err != nil) != tt.wantErr {
				t.Fatalf("FindShare = %q, %v; want %q, err=%v", got, err, tt.want, tt.wantErr)
			}
			if err != nil && !errors.Is(err, ErrShareUnavailable) {
				t.Errorf("error %v does not wrap ErrShareUnavailable", err)
			}
		})
	}
}

// A drive that somebody plugged in is not the exchange of this host only
// because it has a folder of that name.
func TestScanTakesOnlyTheOwnExchange(t *testing.T) {
	root := makeShare(t)
	old := shareCandidates
	t.Cleanup(func() { shareCandidates = old })
	shareCandidates = func() []string { return []string{root} }
	e := &Env{Host: "fedora", StateDir: t.TempDir(), ConfigDir: t.TempDir()}
	find := func() (string, error) {
		e.findShare(ShareWait)
		return e.ShareRoot, e.ShareErr
	}
	// Nobody set this host up: it says what it found and does not use it.
	got, err := find()
	var se *ShareError
	if got != "" || !errors.As(err, &se) || !se.NotSetUp || e.FoundShare() != root ||
		!strings.Contains(err.Error(), "not set up on this host yet") || !strings.HasSuffix(err.Error(), "claude-exchange install --share "+ShellWord(root)) {
		t.Errorf("a host that is not set up: %q, %v", got, err)
	}
	// Its config leaves the place to the scan.
	if err := AtomicWrite(e.ConfigPath(), []byte(`{"host":"fedora"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := find(); got != root || e.FoundShare() != "" {
		t.Errorf("a config without a place: %q, %v", got, err)
	}
	e.Config.ShareRoot = filepath.Join(t.TempDir(), "unplugged")
	if got, err := find(); got != "" || !strings.Contains(err.Error(), "never synced with it") {
		t.Errorf("a foreign exchange: %q, %v", got, err)
	}
	id := filepath.Join(root, "hosts", "fedora", MirrorIDFile)
	if err := AtomicWrite(id, []byte("aaaa 3\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if got, err := find(); got != "" {
		t.Errorf("a host without a manifest: %q, %v", got, err)
	}
	if err := AtomicWrite(filepath.Join(e.StateDir, ManifestFile), []byte(`{"mirror_id":"aaaa","files":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := find(); got != root {
		t.Errorf("the own exchange in another place: %q, %v", got, err)
	}
	// The config was lost, and the state still proves whose exchange it is.
	e.Config.ShareRoot = ""
	if err := os.Remove(e.ConfigPath()); err != nil {
		t.Fatal(err)
	}
	if got, err := find(); got != root {
		t.Errorf("without the config: %q, %v", got, err)
	}
	if err := AtomicWrite(id, []byte("bbbb 3\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if got, err := find(); got != "" {
		t.Errorf("another exchange with the same host name: %q, %v", got, err)
	}
}

// The label of a drive is part of the path, and the message is a command that a
// session may run.
func TestCommandForAnExchangeOnAnotherDrive(t *testing.T) {
	root := filepath.Join(t.TempDir(), "$(touch it's)", ShareFolder)
	if err := AtomicWrite(filepath.Join(root, MarkerFile), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := shareCandidates
	t.Cleanup(func() { shareCandidates = old })
	shareCandidates = func() []string { return []string{root} }
	_, err := FindShare("", filepath.Join(t.TempDir(), "unplugged"), func(string) bool { return false }, ShareWait)
	if err == nil || !strings.HasSuffix(err.Error(), "claude-exchange install --share "+ShellQuote(root)) {
		t.Errorf("got %v", err)
	}
}

func TestFindShareUp(t *testing.T) {
	root := makeShare(t)
	bin := filepath.Join(root, "bin")
	os.MkdirAll(bin, 0o755)
	exe := filepath.Join(bin, "claude-exchange-linux-amd64")
	os.WriteFile(exe, []byte("x"), 0o755)
	got, err := FindShareUp(exe)
	if err != nil || got != root {
		t.Errorf("FindShareUp = %q, %v; want %q", got, err, root)
	}
	if _, err := FindShareUp(t.TempDir()); !errors.Is(err, ErrShareUnavailable) {
		t.Errorf("FindShareUp without marker = %v", err)
	}
}

// hangingStat makes every look at a marker hang, as on a network mount whose
// server is gone, and returns the number of looks that were started.
func hangingStat(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	release := make(chan struct{})
	old := statMarker
	statMarker = func(string) (os.FileInfo, error) {
		n.Add(1)
		<-release
		return nil, os.ErrNotExist
	}
	t.Cleanup(func() { statMarker = old; close(release) })
	return &n
}

func TestShareThatDoesNotAnswer(t *testing.T) {
	n := hangingStat(t)
	dir := t.TempDir()
	const wait = 30 * time.Millisecond
	for _, override := range []bool{true, false} {
		over, conf := dir, ""
		if !override {
			over, conf = "", dir
		}
		start := time.Now()
		// scan is on: a root that hangs must not lead to another exchange.
		root, err := FindShare(over, conf, func(string) bool { return true }, wait)
		if took := time.Since(start); took > time.Second {
			t.Errorf("took %s", took)
		}
		var se *ShareError
		if root != "" || !errors.As(err, &se) || !se.NoAnswer || !errors.Is(err, ErrShareUnavailable) ||
			!strings.Contains(err.Error(), "does not answer") {
			t.Errorf("FindShare = %q, %v", root, err)
		}
	}
	if got := n.Load(); got != 1 {
		t.Errorf("%d looks hang, want one that all callers share", got)
	}
}

func TestShareAnswersAgain(t *testing.T) {
	root := makeShare(t)
	t.Run("gone", func(t *testing.T) {
		hangingStat(t)
		if _, answered := LookAtShare(root, 10*time.Millisecond); answered {
			t.Error("a hanging look answered")
		}
	})
	for deadline := time.Now().Add(5 * time.Second); !IsShareRoot(root); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the share root is not found after it came back")
		}
	}
}
