package items

import (
	"path/filepath"
	"testing"
)

// A skill that the other host once took from this host and adapted is out of
// sight; when that host upgrades it to a higher version, it is one line of
// information again.
func TestAdaptedThereThenUpgradedThere(t *testing.T) {
	w := newWorld(t)
	w.skill("", "garden", "Garden plans, the shell edition.", map[string]string{".garden_version": "1.4.102\n"})
	w.skill("fedora", "garden", "Graphs, adapted on fedora.", map[string]string{".garden_version": "1.4.102\n"})
	mine, err := skillEntries(side{env: w.env, dir: w.claude})
	if err != nil || len(mine) != 1 {
		t.Fatalf("local skills: %v, %v", mine, err)
	}
	writeFile(t, filepath.Join(w.share, "hosts", "fedora", "state", "decisions.json"),
		`{"skill:garden@debian": {"decision": "merged", "hash": "`+mine[0].hash+`", "at": "2026-12-18T10:00:00Z", "note": "not copied, adapted"}}`)
	w.want("skill:garden", "hidden adapted_there")

	w.skill("fedora", "garden", "Graphs, upgraded on fedora.", map[string]string{".garden_version": "1.4.131\n"})
	it := w.want("skill:garden", "info newer_there")
	if it.Why != "newer version on fedora (1.4.131, here 1.4.102); update it with its own installer, do not copy files" {
		t.Errorf("sentence = %q", it.Why)
	}
	// A settled pair from the run before does not hide it either.
	w.want("skill:garden", "info newer_there")
	// A lower version there stays out of sight.
	w.skill("fedora", "garden", "Graphs, an older one.", map[string]string{".garden_version": "0.9.100\n"})
	if got := disp(w.want("skill:garden", "hidden adapted_there")); got != "hidden adapted_there" {
		t.Errorf("lower version there: %s", got)
	}
}
