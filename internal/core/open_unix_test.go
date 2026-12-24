//go:build linux

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHasDisplay(t *testing.T) {
	for _, tt := range []struct {
		x11, wayland string
		want         bool
	}{
		{"", "", false},
		{":0", "", true},
		{"", "wayland-0", true},
		{":1", "wayland-1", true},
	} {
		t.Setenv("DISPLAY", tt.x11)
		t.Setenv("WAYLAND_DISPLAY", tt.wayland)
		if got := HasDisplay(); got != tt.want {
			t.Errorf("HasDisplay with DISPLAY=%q WAYLAND_DISPLAY=%q = %v, want %v", tt.x11, tt.wayland, got, tt.want)
		}
	}
}

// OpenURL starts the opener itself, with the address as its one argument:
// no shell reads it, so "&" and ";" in an address stay part of the address.
func TestOpenURL(t *testing.T) {
	bin := t.TempDir()
	out := filepath.Join(t.TempDir(), "out")
	script := "#!/bin/sh\nprintf '%s\\n' \"$#\" \"$1\" > \"" + out + ".tmp\"\nmv \"" + out + ".tmp\" \"" + out + "\"\n"
	if err := os.WriteFile(filepath.Join(bin, "xdg-open"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	url := "http://127.0.0.1:1/r/abc/?a=1&b=2;echo $HOME `id`"
	if err := OpenURL(url); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var data []byte
	for time.Now().Before(deadline) {
		if data, _ = os.ReadFile(out); len(data) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got, want := string(data), "1\n"+url+"\n"; got != want {
		t.Errorf("the opener got %q, want %q", got, want)
	}

	// Without an opener the error says what is missing.
	t.Setenv("PATH", t.TempDir())
	err := OpenURL(url)
	if err == nil || !strings.Contains(err.Error(), "xdg-open is not installed") {
		t.Errorf("OpenURL without xdg-open: %v", err)
	}
}
