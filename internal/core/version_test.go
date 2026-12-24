package core

import "testing"

func TestVersionBefore(t *testing.T) {
	for v, want := range map[string]bool{"1.3.0": true, "1.2.2": true, "1.1.202612190000": true, "1.4": false, "1.4.0": false, "1.10.0": false, "1.4.0-dev.1": false, "dev": false, "": false} {
		if got := VersionBefore(v, "1.4"); got != want {
			t.Errorf("VersionBefore(%q) = %v", v, got)
		}
	}
}
