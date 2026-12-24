package bank

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// While another host writes, nobody changes a shared area, and every writer
// says who is in the way.
func TestWritersWaitForTheOtherHost(t *testing.T) {
	newShare(t)
	windows := envAs(t, "windows", testNow)
	fedora := envAs(t, "fedora", testNow)
	src := filepath.Join(t.TempDir(), "hello.sh")
	writeFile(t, src, "echo hello\n")

	if _, err := Remember(fedora, Memory{Name: "kept", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	h, err := HandoffCreate(fedora, Handoff{Title: "Open task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InboxPut(windows, "fedora", []string{src}, "", false); err != nil {
		t.Fatal(err)
	}
	unlock, err := core.ShareLock(windows, core.BankLock)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	writers := map[string]func() error{
		"remember": func() error {
			_, err := Remember(fedora, Memory{Name: "new", Description: "d", Body: "b"})
			return err
		},
		"forget": func() error { return Forget(fedora, "kept") },
		"tool save": func() error {
			_, _, err := ToolSave(fedora, Manifest{Name: "hello", Description: "d"}, []FileSpec{{Src: src}}, false)
			return err
		},
		"handoff create": func() error { _, err := HandoffCreate(fedora, Handoff{Title: "Second"}); return err },
		"handoff close":  func() error { _, err := HandoffClose(fedora, h.ID, ""); return err },
		"inbox put":      func() error { _, err := InboxPut(fedora, "windows", []string{src}, "", false); return err },
		"inbox remove":   func() error { return InboxRemove(fedora, "hello.sh") },
	}
	var wg sync.WaitGroup
	for name, write := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := write()
			if !errors.Is(err, core.ErrLocked) || !strings.Contains(err.Error(), "the host windows is writing") {
				t.Errorf("%s: err = %v", name, err)
			}
		}()
	}
	wg.Wait()

	for _, p := range []string{"memory/new.md", "tools/hello", "inbox/windows/hello.sh"} {
		if core.Exists(filepath.Join(fedora.ShareRoot, filepath.FromSlash(p))) {
			t.Errorf("%s was written although the exchange was locked", p)
		}
	}
	for _, p := range []string{"memory/kept.md", "inbox/fedora/hello.sh"} {
		if !core.Exists(filepath.Join(fedora.ShareRoot, filepath.FromSlash(p))) {
			t.Errorf("%s is gone although the exchange was locked", p)
		}
	}
	entries, _ := os.ReadDir(fedora.SharePath("inbox", "windows"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("the refused entry left %s behind", e.Name())
		}
	}
}

// Two hosts save at the same moment: nothing is lost and the index names
// everything.
func TestTwoHostsWriteAtOnce(t *testing.T) {
	newShare(t)
	envs := []*core.Env{envAs(t, "windows", testNow), envAs(t, "fedora", testNow)}
	var wg sync.WaitGroup
	for _, env := range envs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 8 {
				if _, err := Remember(env, Memory{Name: fmt.Sprintf("%s-%d", env.Host, i), Description: "d", Body: "b"}); err != nil {
					t.Error(err)
				}
				if _, err := HandoffCreate(env, Handoff{Title: "Same title"}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	index := readFile(t, envs[0].SharePath("memory", "MEMORY.md"))
	if n := strings.Count(index, "\n"); n != 16 {
		t.Errorf("the index has %d lines, want 16:\n%s", n, index)
	}
	if hs, err := HandoffList(envs[0], "", ""); err != nil || len(hs) != 16 {
		t.Errorf("%d handoffs, want 16 (%v)", len(hs), err)
	}
}
