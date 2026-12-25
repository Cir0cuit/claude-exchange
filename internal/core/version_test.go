package core

import "testing"

func TestVersionBefore(t *testing.T) {
	for v, want := range map[string]bool{"1.3.0": true, "1.2.2": true, "1.1.202612190000": true, "1.4": false, "1.4.0": false, "1.10.0": false, "1.4.0-dev.1": false, "dev": false, "": false} {
		if got := VersionBefore(v, "1.4"); got != want {
			t.Errorf("VersionBefore(%q) = %v", v, got)
		}
	}
}

func TestNewerRelease(t *testing.T) {
	for _, tt := range []struct {
		version, there string
		want           bool
	}{
		{"1.4.5", "1.4.4", true},
		{"1.10", "1.9.9", true},
		{"1.4.5", "1.4.5", false},
		{"1.4.5.0", "1.4.5", false},
		{"1.4.4", "1.4.5", false},
		{"1.4.5", "1.4.5-dev.202612251900", true},
		{"1.4.4", "1.4.5-dev.202612251900", false},
		{"1.4.5-dev.202612251900", "1.4.4", false},
		{"dev", "1.4.4", false},
		{"1.4.5", "dev", false},
		{"1.4.5", "", false},
		{"", "", false},
	} {
		if got := NewerRelease(tt.version, tt.there); got != tt.want {
			t.Errorf("NewerRelease(%q, %q) = %v", tt.version, tt.there, got)
		}
	}
}
