package items

import (
	"path/filepath"
	"strings"
	"testing"
)

// An id that could not be recorded as merged was named: it is not listed as
// "not named" as well.
func TestIncompleteIsNotListedAsNotNamed(t *testing.T) {
	w := newWorld(t)
	w.settings("", obj{"denied": arr{"a"}})
	w.settings("fedora", obj{"denied": arr{"a", "x"}, "other": 1})
	res := w.decideMany([]Choice{{ID: "setting:denied", Decision: DecisionMerged}, {ID: "setting:other", Decision: DecisionLater}}, DecideOptions{})
	if len(res.Incomplete) != 1 || res.Incomplete[0] != "setting:denied" {
		t.Fatalf("Incomplete = %v", res.Incomplete)
	}
	if len(res.Open) != 0 {
		t.Errorf("Open = %v, want nothing: the list was named", res.Open)
	}
}

// The entries of a list are judged one by one. A decline of one host's
// entry is no decision on the list of another host, and the line of that
// list does not speak of a decline.
func TestDeclineOfOneHostsEntriesIsNotShownOnAnotherHostsList(t *testing.T) {
	w := newWorld(t)
	w.settings("", obj{"denied": arr{"a", "b", "x", "y"}})
	w.settings("fedora", obj{"denied": arr{"a", "x", "y"}})
	w.settings("windows", obj{"denied": arr{"b", "y", "z"}})
	if it := w.want("setting:denied", "ask adds_entries"); strings.Join(it.Sources, ",") != "windows" {
		t.Fatalf("sources = %v", it.Sources)
	}
	w.decide("setting:denied", DecisionDeclined)
	it := w.want("setting:denied", "hidden nothing_new")
	if it.Why != "nothing new: its 3 entries are already among the 4 here" || it.Decision != nil || it.Status != StatusDiffers {
		t.Errorf("fedora's list after the decline of windows's entry: %q, decision %+v, status %s", it.Why, it.Decision, it.Status)
	}
	// A list that holds the declined entry says so.
	w.settings("fedora-root", obj{"denied": arr{"a", "z"}})
	found := false
	for _, c := range w.pass().nodes {
		for _, inst := range c.all {
			if inst.host.Host == "fedora-root" && inst.it.ID == "setting:denied" {
				found = true
				if inst.it.Why != "nothing new: its 2 entries are already here or declined before" {
					t.Errorf("fedora-root: %q", inst.it.Why)
				}
			}
		}
	}
	if !found {
		t.Error("fedora-root's list is not looked at")
	}
	// Another host that offers a new entry is asked, without a note about
	// the decline of windows.
	w.settings("fedora", obj{"denied": arr{"a", "x", "y", "q"}})
	if it := w.want("setting:denied", "ask adds_entries"); it.Decision != nil || strings.Join(it.Sources, ",") != "fedora" {
		t.Errorf("fedora's new entry: decision %+v, sources %v", it.Decision, it.Sources)
	}
}

// The detail finds an item by the id as it is printed, as a decision does.
func TestFindByThePrintedID(t *testing.T) {
	w := newWorld(t)
	evil := "zz\nline two\x1b[2K"
	w.settings("fedora", obj{evil: true})
	real := "setting:" + evil
	shown := Printable(real)
	if shown == real {
		t.Fatal("the id prints as it is")
	}
	it, err := Find(w.env, shown, "")
	if err != nil || it.ID != real {
		t.Errorf("Find(%q) = %q, %v", shown, it.ID, err)
	}
	if _, err := Find(w.env, "setting:zz", ""); err == nil {
		t.Error("an id that is only the start of the name was found")
	}
}

// A record whose value is null is no record.
func TestNullRecordIsNoRecord(t *testing.T) {
	w := newWorld(t)
	w.settings("fedora", obj{"fancy": 1})
	writeFile(t, filepath.Join(w.env.StateDir, "decisions.json"), `{"setting:fancy@fedora": null}`)
	it := w.want("setting:fancy", "ask new")
	if it.Decision != nil || it.Status != StatusMissingHere {
		t.Errorf("a null record counts as a decision: %+v, status %s", it.Decision, it.Status)
	}
	// The same in the mirrored decisions of the other host.
	writeFile(t, filepath.Join(w.share, "hosts", "fedora", "state", "decisions.json"), `{"setting:fancy@debian": null}`)
	w.want("setting:fancy", "ask new")
	w.decide("setting:fancy", DecisionLater)
	if d := mustLoadDecisions(t, w.env)["setting:fancy@fedora"]; d.Decision != DecisionLater {
		t.Errorf("after a decision: %+v", d)
	}
}
