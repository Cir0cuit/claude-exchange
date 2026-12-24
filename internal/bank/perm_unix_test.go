//go:build !windows

package bank

import (
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func init() {
	// A restrictive umask makes a missed SharePerm call visible.
	syscall.Umask(0o077)
}

// assertSharePerms checks that everything under the share root, except the
// marker the test created, has the permissions of DESIGN §2 for an exchange
// that every account may use.
func assertSharePerms(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root || d.Name() == core.MarkerFile {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		perm := info.Mode().Perm()
		switch {
		case d.IsDir() && perm != 0o777:
			t.Errorf("folder %s has mode %o, want 777", path, perm)
		case !d.IsDir() && perm != 0o666 && perm != 0o777:
			t.Errorf("file %s has mode %o, want 666 or 777", path, perm)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
