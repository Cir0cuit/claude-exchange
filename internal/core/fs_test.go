package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a", "b", "f.json")
	for _, content := range []string{"first", "second, longer"} {
		if err := AtomicWrite(path, []byte(content), 0o666); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != content {
			t.Errorf("content = %q, want %q", got, content)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o666 {
			t.Errorf("perm = %v, want 0666 regardless of umask", st.Mode().Perm())
		}
	}
}

func TestCopyFileKeepsMtime(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "out", "dst.txt")
	os.WriteFile(src, []byte("hello"), 0o640)
	mt := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
	os.Chtimes(src, mt, mt)
	os.MkdirAll(filepath.Dir(dst), 0o755)
	os.WriteFile(dst, []byte("old content that is longer"), 0o644)

	if err := CopyFile(src, dst); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "hello" || !st.ModTime().Equal(mt) {
		t.Errorf("dst = %q, mtime %v; want hello, %v", got, st.ModTime(), mt)
	}
	if err := CopyFile(filepath.Join(dir, "missing"), dst); err == nil {
		t.Error("copying a missing file succeeded")
	}
	if err := CopyFile(dir, filepath.Join(dir, "x")); err == nil {
		t.Error("copying a directory succeeded")
	}
}

func TestAppendTail(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "s.jsonl")
	dst := filepath.Join(dir, "d.jsonl")
	os.WriteFile(src, []byte("line1\nline2\nline3\n"), 0o644)
	os.WriteFile(dst, []byte("line1\n"), 0o644)
	mt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	os.Chtimes(src, mt, mt)

	n, err := AppendTail(src, dst, 6)
	if err != nil || n != 12 {
		t.Fatalf("AppendTail = %d, %v", n, err)
	}
	got, _ := os.ReadFile(dst)
	st, _ := os.Stat(dst)
	if string(got) != "line1\nline2\nline3\n" || !st.ModTime().Equal(mt) {
		t.Errorf("dst = %q, mtime %v", got, st.ModTime())
	}
	// dst size no longer matches the offset: refuse rather than corrupt.
	if _, err := AppendTail(src, dst, 6); err == nil {
		t.Error("AppendTail with a wrong offset succeeded")
	}
	if _, err := AppendTail(src, dst, 1000); err == nil {
		t.Error("AppendTail past the end succeeded")
	}
}

func TestMkdirShareAndSharePerm(t *testing.T) {
	base := t.TempDir()
	deep := filepath.Join(base, "a", "b", "c")
	if err := MkdirShare(deep); err != nil {
		t.Fatal(err)
	}
	if err := MkdirShare(deep); err != nil {
		t.Fatalf("second MkdirShare: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	for _, p := range []string{filepath.Join(base, "a"), filepath.Join(base, "a", "b"), deep} {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o777 {
			t.Errorf("%s perm = %v, want 0777", p, st.Mode().Perm())
		}
	}
	f := filepath.Join(deep, "f")
	x := filepath.Join(deep, "x")
	os.WriteFile(f, nil, 0o600)
	os.WriteFile(x, nil, 0o700)
	SharePerm(f)
	SharePerm(x)
	SharePerm(filepath.Join(deep, "missing")) // no panic, no error
	if st, _ := os.Stat(f); st.Mode().Perm() != 0o666 {
		t.Errorf("file perm = %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(x); st.Mode().Perm() != 0o777 {
		t.Errorf("executable perm = %v", st.Mode().Perm())
	}
}

func TestInsideDir(t *testing.T) {
	base := filepath.Join(t.TempDir(), "inbox")
	sep := string(filepath.Separator)
	tests := []struct {
		path string
		want bool
	}{
		{base + sep + "x", true},
		{base + sep + "x" + sep + "y", true},
		{base, false},
		{base + sep + ".." + sep + "other", false},
		{base + "-evil" + sep + "x", false},
		{filepath.Dir(base), false},
		{"", false},
		{base + sep + "..x", true},
	}
	for _, tt := range tests {
		if got := InsideDir(base, tt.path); got != tt.want {
			t.Errorf("InsideDir(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestHumanSize(t *testing.T) {
	tests := map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KB", 1536: "1.5 KB",
		25 * 1024 * 1024: "25 MB", 3 << 30: "3.0 GB", -2048: "-2.0 KB"}
	for n, want := range tests {
		if got := HumanSize(n); got != want {
			t.Errorf("HumanSize(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestHashes(t *testing.T) {
	h := HashString("abc")
	if len(h) != 16 || h != HashBytes([]byte("abc")) || h == HashString("abd") {
		t.Errorf("HashString = %q", h)
	}
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte("abc"), 0o644)
	if hf, err := HashFile(p); err != nil || hf != h {
		t.Errorf("HashFile = %q, %v", hf, err)
	}
	if !strings.HasPrefix(h, "ba7816bf") {
		t.Errorf("not sha256: %q", h)
	}
}

func TestDiskFree(t *testing.T) {
	n, err := DiskFree(t.TempDir())
	if err != nil || n == 0 {
		t.Errorf("DiskFree = %d, %v", n, err)
	}
	if _, err := DiskFree(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("DiskFree of a missing path succeeded")
	}
}

func TestCopyFileOfReadOnlySourceStaysReplaceable(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.txt"), filepath.Join(dir, "out", "dst.txt")
	os.WriteFile(src, []byte("v1"), 0o444)
	if err := CopyFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(dst); st.Mode().Perm()&0o200 == 0 {
		t.Fatalf("copy of a read-only file is read-only (%v); the next update could not replace it", st.Mode().Perm())
	}
	os.Chmod(src, 0o644)
	os.WriteFile(src, []byte("v2"), 0o444)
	if err := CopyFile(src, dst); err != nil {
		t.Fatalf("second copy failed: %v", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "v2" {
		t.Errorf("dst = %q", got)
	}
}

func TestReadFileShared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	os.WriteFile(path, []byte("data"), 0o644)
	got, err := ReadFileShared(path)
	if err != nil || string(got) != "data" {
		t.Fatalf("ReadFileShared = %q, %v", got, err)
	}
	if _, err := ReadFileShared(path + ".missing"); !os.IsNotExist(err) {
		t.Errorf("missing file error = %v, want not-exist", err)
	}
}
