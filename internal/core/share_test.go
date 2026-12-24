package core

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
			got, err := FindShare(tt.override, tt.config, false)
			if got != tt.want || (err != nil) != tt.wantErr {
				t.Fatalf("FindShare = %q, %v; want %q, err=%v", got, err, tt.want, tt.wantErr)
			}
			if err != nil && !errors.Is(err, ErrShareUnavailable) {
				t.Errorf("error %v does not wrap ErrShareUnavailable", err)
			}
		})
	}
}

func TestFindShareUp(t *testing.T) {
	root := makeShare(t)
	bin := filepath.Join(root, "bin")
	os.MkdirAll(bin, 0o755)
	exe := filepath.Join(bin, "cx-linux-amd64")
	os.WriteFile(exe, []byte("x"), 0o755)
	got, err := FindShareUp(exe)
	if err != nil || got != root {
		t.Errorf("FindShareUp = %q, %v; want %q", got, err, root)
	}
	if _, err := FindShareUp(t.TempDir()); !errors.Is(err, ErrShareUnavailable) {
		t.Errorf("FindShareUp without marker = %v", err)
	}
}
