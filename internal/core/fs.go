package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// AtomicWrite writes data to path through a temp file in the same directory
// and a rename, so readers never see a half-written file. Missing parent
// directories are created. perm is applied exactly (not masked by umask);
// 0o666 stands for a file on the share, which gets the mode SharePerm chooses.
func AtomicWrite(path string, data []byte, perm fs.FileMode) error {
	return atomicReplace(path, perm, func(f *os.File) error {
		_, err := f.Write(data)
		return err
	}, nil)
}

// atomicReplace creates a temp file next to path, lets fill write it, sets
// perm (and mtime when non-nil) and renames it over path.
func atomicReplace(path string, perm fs.FileMode, fill func(*os.File) error, mtime *fs.FileInfo) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return fmt.Errorf("cannot create the folder %s: %w", dir, err)
	}
	// The .tmp suffix keeps a leftover from a crash out of the mirror.
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("cannot write in %s: %w", dir, err)
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := fill(f); err != nil {
		return fail(err)
	}
	// Flush before the rename: the caller records the file as done (the
	// mirror manifest) right after, so it must survive a power cut.
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	if perm == 0o666 {
		SharePerm(tmp)
	} else {
		chmodBestEffort(tmp, perm)
	}
	if mtime != nil {
		mt := (*mtime).ModTime()
		if err := os.Chtimes(tmp, mt, mt); err != nil {
			return fail(err)
		}
	}
	if err := renameReplace(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cannot replace %s: %w", path, err)
	}
	return nil
}

// CopyFile copies src to dst atomically, keeping src's permission bits (plus
// the owner's write bit, so a read-only source never makes a copy that later
// updates cannot replace) and modification time. Files copied onto the share
// should get SharePerm after.
func CopyFile(src, dst string) error {
	in, err := OpenShared(src)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", src, err)
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", src, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("cannot copy %s: not a regular file", src)
	}
	return atomicReplace(dst, st.Mode().Perm()|0o200, func(f *os.File) error {
		_, err := io.Copy(f, in)
		return err
	}, &st)
}

// AppendTail appends the bytes of src from fromOffset to its end onto dst,
// whose size must equal fromOffset, then sets dst's mtime to src's. It
// returns the number of bytes appended.
func AppendTail(src, dst string, fromOffset int64) (int64, error) {
	in, err := OpenShared(src)
	if err != nil {
		return 0, fmt.Errorf("cannot read %s: %w", src, err)
	}
	defer in.Close()
	sst, err := in.Stat()
	if err != nil {
		return 0, fmt.Errorf("cannot read %s: %w", src, err)
	}
	if sst.Size() < fromOffset {
		return 0, fmt.Errorf("cannot append from %s: it is shorter (%d bytes) than the offset %d", src, sst.Size(), fromOffset)
	}
	dst0, err := os.Stat(dst)
	if err != nil {
		return 0, fmt.Errorf("cannot append to %s: %w", dst, err)
	}
	if dst0.Size() != fromOffset {
		return 0, fmt.Errorf("cannot append to %s: it has %d bytes, expected %d", dst, dst0.Size(), fromOffset)
	}
	if _, err := in.Seek(fromOffset, io.SeekStart); err != nil {
		return 0, fmt.Errorf("cannot read %s: %w", src, err)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return 0, fmt.Errorf("cannot append to %s: %w", dst, err)
	}
	// Copy only up to the size seen now; a still-growing source is picked up
	// by the next run.
	n, err := io.Copy(out, io.LimitReader(in, sst.Size()-fromOffset))
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, fmt.Errorf("cannot append to %s: %w", dst, err)
	}
	mt := sst.ModTime()
	if err := os.Chtimes(dst, mt, mt); err != nil {
		return n, fmt.Errorf("cannot set the time of %s: %w", dst, err)
	}
	return n, nil
}

// MkdirShare creates path and its missing parents, giving each directory it
// creates share permissions (SharePerm).
func MkdirShare(path string) error {
	path = filepath.Clean(path)
	var created []string
	for p := path; ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); err == nil {
			break
		}
		created = append(created, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	if err := os.MkdirAll(path, 0o777); err != nil {
		return fmt.Errorf("cannot create the folder %s: %w", path, err)
	}
	for _, p := range slices.Backward(created) { // each takes them from the one above
		SharePerm(p)
	}
	return nil
}

// RemoveEmptyTree removes the folder dir when there is no file in it, only
// more empty folders. Folders that lead to a file stay.
func RemoveEmptyTree(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			RemoveEmptyTree(filepath.Join(dir, e.Name()))
		}
	}
	_ = os.Remove(dir) // fails when something is left
}

// InsideDir reports whether path lies strictly below base (base itself is
// not inside). Both are cleaned; symlinks are not resolved.
func InsideDir(base, path string) bool {
	if base == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(absClean(base), absClean(path))
	if err != nil || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// HumanSize formats a byte count as "512 B", "3.4 KB", "12 MB", "1.2 GB".
func HumanSize(n int64) string {
	if n < 0 {
		return "-" + HumanSize(-n)
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	i := -1
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	if v < 10 {
		return fmt.Sprintf("%.1f %s", v, units[i])
	}
	return fmt.Sprintf("%.0f %s", v, units[i])
}

// HashBytes returns the first 16 hex digits of the SHA-256 of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// HashString is HashBytes for a string.
func HashString(s string) string {
	return HashBytes([]byte(s))
}

// HashFile hashes a file's content like HashBytes without loading it whole.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// ReadFileShared is os.ReadFile through OpenShared: on Windows it does not
// stop another program from renaming or deleting the file meanwhile.
func ReadFileShared(path string) ([]byte, error) {
	f, err := OpenShared(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// Exists reports whether path exists (any type, symlinks not followed).
func Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func chmodBestEffort(path string, perm fs.FileMode) {
	_ = os.Chmod(path, perm)
}
