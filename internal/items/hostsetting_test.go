package items

import (
	"testing"
)

// A setting every host keeps for itself is out of sight. From a host with this
// OS, when nothing is set here, it is one line of information: nothing here
// would be replaced.
func TestPerOSSettingThatIsNotSetHere(t *testing.T) {
	w := newWorld(t)
	w.settings("fedora", obj{"statusLine": obj{"type": "command", "command": "status.sh"}, "permissions": obj{"allow": arr{"Read(*)"}}})
	w.settings("windows", obj{"autoUpdatesChannel": "latest"})
	it := w.want("setting:statusLine", "info host_setting")
	if it.Why != "kept per host; set on fedora and not set here" {
		t.Errorf("sentence = %q", it.Why)
	}
	w.want("setting:permissions", "info host_setting")
	// Another OS: out of sight, as before.
	w.want("setting:autoUpdatesChannel", "hidden host_setting")
	// Set here: this host keeps its own.
	w.settings("", obj{"statusLine": obj{"type": "command", "command": "mine.sh"}})
	w.want("setting:statusLine", "hidden host_setting")
	if sum := w.summary(); sum.Total != 0 {
		t.Errorf("a per-host setting is asked: %+v", sum)
	}
}
