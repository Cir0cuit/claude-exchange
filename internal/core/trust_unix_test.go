//go:build !windows

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyMine(t *testing.T) {
	top := t.TempDir()
	for _, p := range []string{top, filepath.Dir(top)} { // nobody else gets into the folder of a test
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(top, "a", "b")
	file := filepath.Join(dir, "f")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(top, "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name             string
		above, dir, file os.FileMode
		fine             bool
	}{
		{"for one user", 0o755, 0o755, 0o644, true},
		{"the file is open", 0o755, 0o755, 0o646, false},
		{"its folder is open", 0o755, 0o777, 0o644, false},
		{"a folder above is open", 0o777, 0o755, 0o644, false},
		{"a folder above is like /tmp", 0o777 | os.ModeSticky, 0o755, 0o644, true},
		{"open, but nobody else gets there", 0o700, 0o777, 0o666, true},
	} {
		for p, mode := range map[string]os.FileMode{filepath.Join(top, "a"): tt.above, dir: tt.dir, file: tt.file} {
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range []string{file, link} {
			if err := OnlyMine(p); (err == nil) != tt.fine {
				t.Errorf("%s: %s: %v", tt.name, p, err)
			}
		}
	}
	if err := OnlyMine(filepath.Join(top, "missing")); err == nil {
		t.Error("a missing file is fine")
	}
	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(top, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := OnlyMine(file); err == nil || !strings.Contains(err.Error(), "chmod go-w "+dir) {
		t.Errorf("the message does not name the folder: %v", err)
	}
	if os.Geteuid() != 0 {
		if err := OnlyMine("/etc/passwd"); err != nil {
			t.Errorf("a file of root: %v", err)
		}
	}
}

func TestGroupIsPrivate(t *testing.T) {
	const users = "root:x:0:0::/root:/bin/sh\nann:x:1000:1000::/home/ann:/bin/sh\nben:x:1001:100::/home/ben:/bin/sh\ncat:x:1002:100::/home/cat:/bin/sh\n"
	for _, tt := range []struct {
		name, groups string
		gid, uid     int
		want         bool
	}{
		{"her own", "ann:x:1000:\nusers:x:100:\n", 1000, 1000, true},
		{"she is named in it", "ann:x:1000:ann\n", 1000, 1000, true},
		{"somebody else is in it", "ann:x:1000:ben\n", 1000, 1000, false},
		{"the main group of several", "users:x:100:\n", 100, 1001, false},
		{"not in the file", "", 1000, 1000, false},
		{"no account in the file", "x:x:2000:\n", 2000, 2000, false},
	} {
		if got := groupIsPrivate(tt.groups, users, tt.gid, tt.uid); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}
