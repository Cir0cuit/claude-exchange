package bank

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core/frontmatter"
)

func TestRememberCreateAndReplace(t *testing.T) {
	newShare(t)
	env := envAs(t, "fedora", "2026-12-01T10:00:00Z")
	m, err := Remember(env, Memory{Name: "lab-access", Description: "Lab over\nssh", Type: "Reference", Body: "Use ssh lab.\n\n"})
	if err != nil {
		t.Fatal(err)
	}
	if m.Created != "2026-12-01" || m.Updated != "2026-12-01" || m.Type != "reference" || m.Description != "Lab over ssh" {
		t.Errorf("created memory = %+v", m)
	}
	want := "---\nname: lab-access\ndescription: Lab over ssh\nmetadata:\n  type: reference\n  origin_host: fedora\n  created: 2026-12-01\n  updated: 2026-12-01\n---\nUse ssh lab.\n"
	if got := readFile(t, m.Path); got != want {
		t.Errorf("file =\n%s\nwant\n%s", got, want)
	}

	env = envAs(t, "windows", "2026-12-19T10:00:00Z")
	m, err = Remember(env, Memory{Name: "lab-access.md", Description: "Lab access", Body: "New body"})
	if err != nil {
		t.Fatal(err)
	}
	f, body := frontmatter.Parse(readFile(t, m.Path))
	if f.Get("metadata.created") != "2026-12-01" || f.Get("metadata.updated") != "2026-12-19" {
		t.Errorf("replace did not keep created: %v", f.Map())
	}
	if f.Get("metadata.type") != "reference" || f.Get("metadata.origin_host") != "windows" || body != "New body\n" {
		t.Errorf("replaced memory = %v, body %q", f.Map(), body)
	}
}

func TestRememberRefusesBadInput(t *testing.T) {
	env := newEnv(t)
	cases := []struct {
		m    Memory
		want string
	}{
		{Memory{Name: "a", Body: "b"}, "description"},
		{Memory{Name: "a", Description: "d", Body: " \n"}, "body"},
		{Memory{Name: "a", Description: "d", Body: "b", Type: "secret"}, "not one of"},
		{Memory{Name: "../x", Description: "d", Body: "b"}, "invalid memory name"},
	}
	for _, c := range cases {
		_, err := Remember(env, c.m)
		wantErr(t, err, c.want)
	}
}

func TestMemoryIndexOrderAndForget(t *testing.T) {
	env := newEnv(t)
	for _, n := range []string{"zeta", "alpha", "mid-one"} {
		if _, err := Remember(env, Memory{Name: n, Description: "about " + n, Type: "project", Body: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	dir := env.SharePath("memory")
	// A stray non-memory file must not reach the index.
	writeFile(t, filepath.Join(dir, "notes.txt"), "x")
	if _, err := Remember(env, Memory{Name: "beta", Description: "about beta", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	want := "- [alpha](alpha.md) — about alpha\n- [beta](beta.md) — about beta\n- [mid-one](mid-one.md) — about mid-one\n- [zeta](zeta.md) — about zeta\n"
	if got := readFile(t, filepath.Join(dir, "MEMORY.md")); got != want {
		t.Errorf("MEMORY.md =\n%s\nwant\n%s", got, want)
	}

	mems, err := Memories(env)
	if err != nil {
		t.Fatal(err)
	}
	if len(mems) != 4 || mems[0].Name != "alpha" || mems[0].Type != "project" || mems[0].OriginHost != "fedora" || mems[0].Body != "x\n" {
		t.Errorf("Memories = %+v", mems)
	}

	if err := Forget(env, "mid-one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".trash", "mid-one.md")); err != nil {
		t.Errorf("forgotten memory not in .trash: %v", err)
	}
	if strings.Contains(readFile(t, filepath.Join(dir, "MEMORY.md")), "mid-one") {
		t.Error("MEMORY.md still lists the forgotten memory")
	}
	// Forgetting a recreated memory again keeps both trashed copies.
	if _, err := Remember(env, Memory{Name: "mid-one", Description: "again", Body: "y"}); err != nil {
		t.Fatal(err)
	}
	if err := Forget(env, "mid-one"); err != nil {
		t.Fatal(err)
	}
	trashed, _ := os.ReadDir(filepath.Join(dir, ".trash"))
	if len(trashed) != 2 {
		t.Errorf(".trash has %d files, want 2", len(trashed))
	}
	wantErr(t, Forget(env, "mid-one"), "no shared memory")
	os.Remove(filepath.Join(dir, "notes.txt")) // written by the test itself
	assertSharePerms(t, env.ShareRoot)
}

func TestMemoriesEmptyBank(t *testing.T) {
	env := newEnv(t)
	mems, err := Memories(env)
	if err != nil || len(mems) != 0 {
		t.Errorf("Memories on an empty share = %v, %v", mems, err)
	}
}
