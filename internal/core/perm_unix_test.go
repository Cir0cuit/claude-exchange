//go:build !windows

package core

import (
	"os"
	"path/filepath"
	"testing"
)

// The folder of the exchange decides who may use what is in it.
func TestSharePerm(t *testing.T) {
	for _, tt := range []struct {
		name            string
		root            os.FileMode
		foreign         bool
		dir, file, prog os.FileMode
	}{
		{"for one user", 0o700, false, 0o700, 0o600, 0o700},
		{"others may look", 0o755, false, 0o700, 0o600, 0o700},
		{"for a group", 0o770, false, 0o770, 0o660, 0o770},
		{"for every account", 0o777, false, 0o777, 0o666, 0o777},
		{"a Windows or network file system", 0o755, true, 0o777, 0o666, 0o777},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old := onForeignFS
			t.Cleanup(func() { onForeignFS = old })
			onForeignFS = func(string) bool { return tt.foreign }
			root := t.TempDir()
			if err := os.Chmod(root, tt.root); err != nil {
				t.Fatal(err)
			}
			deep := filepath.Join(root, "a", "b", "c")
			for range 2 {
				if err := MkdirShare(deep); err != nil {
					t.Fatal(err)
				}
			}
			file, prog, atomic := filepath.Join(deep, "f"), filepath.Join(deep, "x"), filepath.Join(deep, "w")
			os.WriteFile(file, nil, 0o644)
			os.WriteFile(prog, nil, 0o755)
			SharePerm(file)
			SharePerm(prog)
			SharePerm(filepath.Join(deep, "missing")) // no panic, no error
			if err := AtomicWrite(atomic, nil, 0o666); err != nil {
				t.Fatal(err)
			}
			for p, want := range map[string]os.FileMode{
				filepath.Join(root, "a"): tt.dir, filepath.Join(root, "a", "b"): tt.dir, deep: tt.dir,
				file: tt.file, atomic: tt.file, prog: tt.prog,
			} {
				if st, err := os.Stat(p); err != nil || st.Mode().Perm() != want {
					t.Errorf("%s has %v, want %v (%v)", p, st.Mode().Perm(), want, err)
				}
			}
			if got := OpenToOthers(root); (got == root) != (!tt.foreign && tt.root&0o022 != 0) {
				t.Errorf("OpenToOthers = %q", got)
			}
		})
	}
}
