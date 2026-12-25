//go:build windows

package core

import (
	"os"
	"path/filepath"
	"testing"
)

// The calls of Windows give text that can be read: the folder of a test is made
// by this user.
func TestSecurityText(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	me, err := userSID()
	if err != nil {
		t.Fatal(err)
	}
	sddl, err := securityText(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := sddlOnlyMine(sddl, me, false); err != nil {
		t.Errorf("%v; user %s, %s", err, me, sddl)
	}
	if _, err := securityText(file + ".missing"); err == nil {
		t.Error("a missing file has permissions")
	}
	if err := OnlyMine(file); err != nil {
		t.Logf("a folder above the test: %v", err)
	}
}
