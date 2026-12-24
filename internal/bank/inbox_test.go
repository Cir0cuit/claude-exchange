package bank

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInboxPutListRemove(t *testing.T) {
	newShare(t)
	env := envAs(t, "fedora", "2026-12-19T10:00:00Z")
	src := t.TempDir()
	file := filepath.Join(src, "report.pdf")
	writeFile(t, file, "pdf-bytes")
	proj := filepath.Join(src, "project")
	writeFile(t, filepath.Join(proj, "main.go"), "package main\n")
	writeFile(t, filepath.Join(proj, ".git", "HEAD"), "ref: main\n")
	writeFile(t, filepath.Join(proj, "node_modules", "x.js"), "x")
	writeFile(t, filepath.Join(proj, "web", "Code Cache", "blob"), "x")

	rep, err := InboxPut(env, "Windows", []string{file, proj}, "for the\ttest\nrun", false)
	if err != nil {
		t.Fatal(err)
	}
	box := env.SharePath("inbox", "windows")
	if rep.Files != 3 || len(rep.Items) != 2 || len(rep.Skipped) != 2 {
		t.Errorf("report = %+v", rep)
	}
	if got := readFile(t, filepath.Join(box, "project", ".git", "HEAD")); got != "ref: main\n" {
		t.Errorf(".git was not kept: %q", got)
	}
	for _, skipped := range []string{"project/node_modules", "project/web/Code Cache"} {
		if _, err := os.Stat(filepath.Join(box, filepath.FromSlash(skipped))); err == nil {
			t.Errorf("%s should have been skipped", skipped)
		}
	}
	logText := readFile(t, filepath.Join(box, ".log"))
	wantLog := "2026-12-19T10:00:00Z\tfedora\treport.pdf\tfor the test run\n2026-12-19T10:00:00Z\tfedora\tproject\tfor the test run\n"
	if logText != wantLog {
		t.Errorf(".log =\n%q\nwant\n%q", logText, wantLog)
	}

	// A second put of the same name is refused, and nothing is copied.
	writeFile(t, file, "pdf-v2")
	other := filepath.Join(t.TempDir(), "other.txt")
	writeFile(t, other, "o")
	_, err = InboxPut(env, "windows", []string{other, file}, "", false)
	wantErr(t, err, "pass overwrite")
	if _, err := os.Stat(filepath.Join(box, "other.txt")); err == nil {
		t.Error("a refused put still copied other.txt")
	}
	// With overwrite it replaces, also a folder by a file.
	env = envAs(t, "debian", "2026-12-19T12:00:00Z")
	if _, err := InboxPut(env, "windows", []string{file}, "v2", true); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(box, "report.pdf")); got != "pdf-v2" {
		t.Errorf("overwritten file = %q", got)
	}
	projFile := filepath.Join(t.TempDir(), "project")
	writeFile(t, projFile, "now a file")
	if _, err := InboxPut(env, "windows", []string{projFile}, "", true); err != nil {
		t.Fatal(err)
	}

	list, err := InboxList(env, "windows")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("InboxList = %+v", list)
	}
	byName := map[string]InboxEntry{}
	for _, e := range list {
		byName[e.Name] = e
	}
	rpt := byName["report.pdf"]
	if rpt.From != "debian" || rpt.Note != "v2" || rpt.Size != 6 || rpt.IsDir || rpt.Time.Format("15:04") != "12:00" {
		t.Errorf("report.pdf entry = %+v", rpt)
	}
	if p := byName["project"]; p.IsDir || p.Size != int64(len("now a file")) {
		t.Errorf("project entry = %+v", p)
	}

	// Remove works only on this host's own inbox.
	err = InboxRemove(env, "report.pdf")
	wantErr(t, err, "has no entry")
	env = envAs(t, "windows", "2026-12-19T13:00:00Z")
	own, err := InboxList(env, "")
	if err != nil || len(own) != 2 {
		t.Fatalf("own inbox = %v, %v", own, err)
	}
	wantErr(t, InboxRemove(env, ".log"), "cannot be removed")
	wantErr(t, InboxRemove(env, "../fedora"), "invalid")
	if err := InboxRemove(env, "report.pdf"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(box, "report.pdf")); err == nil {
		t.Error("report.pdf was not removed")
	}
	assertSharePerms(t, env.ShareRoot)
}

func TestInboxPutDirectoryListing(t *testing.T) {
	env := newEnv(t)
	dir := filepath.Join(t.TempDir(), "bundle")
	writeFile(t, filepath.Join(dir, "a.txt"), "aaa")
	writeFile(t, filepath.Join(dir, "sub", "b.txt"), "bb")
	if _, err := InboxPut(env, "fedora", []string{dir}, "", false); err != nil {
		t.Fatal(err)
	}
	list, err := InboxList(env, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].IsDir || list[0].Size != 5 || list[0].Files != 2 || list[0].From != "fedora" {
		t.Errorf("InboxList = %+v", list)
	}
}

func TestInboxPutRefusesBadInput(t *testing.T) {
	env := newEnv(t)
	file := filepath.Join(t.TempDir(), "a.txt")
	writeFile(t, file, "a")
	cases := []struct {
		to    string
		paths []string
		want  string
	}{
		{"../fedora", []string{file}, "not a host name"},
		{"", []string{file}, "not a host name"},
		{"debian", nil, "no paths"},
		{"debian", []string{"relative.txt"}, "not an absolute path"},
		{"debian", []string{file + ".missing"}, "does not exist"},
		{"debian", []string{file, file}, "two of the paths"},
	}
	for _, c := range cases {
		_, err := InboxPut(env, c.to, c.paths, "", false)
		wantErr(t, err, c.want)
	}
	if entries, _ := os.ReadDir(env.SharePath("inbox")); len(entries) != 0 {
		t.Errorf("refused puts wrote to the inbox: %v", entries)
	}
	_, err := InboxList(env, "bad host")
	if err == nil || !strings.Contains(err.Error(), "not a host name") {
		t.Errorf("InboxList with a bad host: %v", err)
	}
}

// A put with overwrite whose copy fails leaves the existing entry intact.
func TestInboxOverwriteFailureKeepsOldEntry(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("no file is unreadable here")
	}
	newShare(t)
	env := envAs(t, "fedora", "2026-12-19T10:00:00Z")
	file := filepath.Join(t.TempDir(), "report.txt")
	writeFile(t, file, "important v1")
	if _, err := InboxPut(env, "windows", []string{file}, "", false); err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, "v2")
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(file, 0o644)
	if _, err := InboxPut(env, "windows", []string{file}, "", true); err == nil {
		t.Fatal("put of an unreadable file succeeded")
	}
	box := env.SharePath("inbox", "windows")
	if got := readFile(t, filepath.Join(box, "report.txt")); got != "important v1" {
		t.Errorf("old entry = %q", got)
	}
	entries, _ := os.ReadDir(box)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp copy left behind: %s", e.Name())
		}
	}
	// A successful overwrite of a folder by a file leaves no temp names.
	os.Chmod(file, 0o644)
	if _, err := InboxPut(env, "windows", []string{file}, "", true); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(box, "report.txt")); got != "v2" {
		t.Errorf("overwritten entry = %q", got)
	}
}

// A build folder inside a sent project stays here; one sent by name goes.
func TestInboxPutLeavesOutBuilds(t *testing.T) {
	env := newEnv(t)
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	src := filepath.Join(t.TempDir(), "project")
	for name, content := range map[string]string{
		"install.sh": "#!/bin/sh", "CMakeLists.txt": "p", "out/CMakeCache.txt": "c", "out/app": "x", "build/notes.md": "n",
	} {
		writeFile(t, filepath.Join(src, filepath.FromSlash(name)), content)
	}
	rep, err := InboxPut(env, "beta", []string{src}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	dst := rep.Items[0]
	if exists(filepath.Join(dst, "out")) || !exists(filepath.Join(dst, "install.sh")) || !exists(filepath.Join(dst, "build", "notes.md")) {
		t.Errorf("wrong files in %s", dst)
	}
	if len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0], "build folder") {
		t.Errorf("Skipped = %q", rep.Skipped)
	}
	rep, err = InboxPut(env, "beta", []string{filepath.Join(src, "out")}, "", false)
	if err != nil || rep.Files != 2 {
		t.Errorf("a build folder sent by name: %d files, %v", rep.Files, err)
	}
}
