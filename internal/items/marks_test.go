package items

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The counts kept with a skill's file answer "made for the other OS only"
// exactly as searching the text does, on either OS.
func TestMarkCountsAnswerLikeTheText(t *testing.T) {
	for _, tt := range []struct{ win, unix int }{{12, 26}, {19, 0}, {4, 0}, {3, 0}, {2, 0}, {3, 3}, {3, 1}, {0, 0}, {0, 5}, {0, 3}, {1, 0}, {1, 4}} {
		text := markerText(tt.win, tt.unix)
		marks := markCounts(text)
		if want := []int{min(tt.win, minForeignMarkers), min(tt.unix, minForeignMarkers)}; !reflect.DeepEqual(marks, want) {
			t.Errorf("%d/%d text: counted %v, want %v", tt.win, tt.unix, marks, want)
		}
		for _, selfOS := range []string{"linux", "windows"} {
			want := foreignOnly(selfOS, text)
			if got := foreignOnlyCounted(selfOS, marks); got != want {
				t.Errorf("on %s, %d/%d text: the counts say %v, the text says %v", selfOS, tt.win, tt.unix, got, want)
			}
			if got := madeForOtherOS(selfOS, &entry{text: text, marks: marks}); got != want {
				t.Errorf("on %s, %d/%d text with counts: %v, want %v", selfOS, tt.win, tt.unix, got, want)
			}
			// Without counts (an agent, a command, a very large file) the
			// text is searched.
			if got := madeForOtherOS(selfOS, &entry{text: text}); got != want {
				t.Errorf("on %s, %d/%d text without counts: %v, want %v", selfOS, tt.win, tt.unix, got, want)
			}
		}
	}
}

func TestSkillMarksAreCountedOncePerFileVersion(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "state", hashCacheName)
	load := func() *hashCache {
		c := &hashCache{path: cachePath, old: map[string]cachedFile{}, used: map[string]cachedFile{}}
		if data, err := os.ReadFile(cachePath); err == nil {
			if err := json.Unmarshal(data, &c.old); err != nil {
				t.Fatal(err)
			}
		}
		return c
	}
	put := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	skill := filepath.Join(dir, "skills", "s", "SKILL.md")
	other := filepath.Join(dir, "skills", "s", "notes.md")
	windowsText := markerText(4, 0)
	put(skill, windowsText)
	put(other, windowsText)

	c := load()
	if c.marks(skill) != nil {
		t.Error("counts before the file was looked at")
	}
	if _, _, _, ok := c.fileSum(skill); !ok {
		t.Fatal("no sum")
	}
	c.fileSum(other)
	if got := c.marks(skill); !reflect.DeepEqual(got, []int{3, 0}) {
		t.Errorf("counts of a new SKILL.md = %v, want [3 0]", got)
	}
	if got := c.marks(other); got != nil {
		t.Errorf("counts of another file = %v, want none: only SKILL.md says what a skill is made for", got)
	}
	c.save(true)

	// A warm cache answers without reading the file: same size and time,
	// other content.
	st, err := os.Stat(skill)
	if err != nil {
		t.Fatal(err)
	}
	put(skill, strings.Repeat("x", len(windowsText)))
	os.Chtimes(skill, st.ModTime(), st.ModTime())
	c = load()
	c.fileSum(skill)
	if got := c.marks(skill); !reflect.DeepEqual(got, []int{3, 0}) {
		t.Errorf("warm cache: counts %v, want the kept [3 0]", got)
	}
	if c.dirty {
		t.Error("a warm cache was marked as changed")
	}

	// A file that changed is counted again.
	put(skill, markerText(1, 2))
	later := st.ModTime().Add(time.Minute)
	os.Chtimes(skill, later, later)
	c = load()
	c.fileSum(skill)
	if got := c.marks(skill); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Errorf("changed file: counts %v, want [1 2]", got)
	}
	c.save(true)

	// An entry written before the counts existed is read again, once.
	c = load()
	e := c.old[skill]
	e.K = nil
	c.old[skill] = e
	c.fileSum(skill)
	if got := c.marks(skill); !reflect.DeepEqual(got, []int{1, 2}) || !c.dirty {
		t.Errorf("entry without counts: counts %v, changed %v; want [1 2] and a cache to save", got, c.dirty)
	}

	// A SKILL.md over 1 MiB is not counted; its text is searched each time.
	big := filepath.Join(dir, "skills", "big", "SKILL.md")
	put(big, windowsText+strings.Repeat("word ", 220000))
	c = load()
	c.fileSum(big)
	if got := c.marks(big); got != nil {
		t.Errorf("counts of a file over 1 MiB = %v, want none", got)
	}
}

// A skill's entry carries the counts of its SKILL.md, and sorting gives the
// same result on a cold and on a warm cache.
func TestSkillEntryCarriesMarks(t *testing.T) {
	f := newFixture(t)
	f.env.OS = "linux" // the fixture plays a Linux host wherever the test runs
	f.hostInfo("windows", "windows", "wu", `C:\Users\wu`)
	f.mirror("windows", "skills/win-only/SKILL.md", markerText(5, 0))
	f.mirror("windows", "skills/both/SKILL.md", markerText(5, 1))
	f.mirror("windows", "skills/both/SKILL.md.bak", markerText(9, 0))

	for _, pass := range []string{"cold", "warm"} {
		entries, err := skillEntries(f.mirrorSide("windows"))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string][]int{}
		for _, e := range entries {
			got[e.key] = e.marks
		}
		if want := map[string][]int{"win-only": {3, 0}, "both": {3, 1}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s cache: counts %v, want %v", pass, got, want)
		}
		items := f.diff(Filter{Kinds: []string{KindSkill}})
		reasons := map[string]string{}
		for _, it := range items {
			reasons[it.ID] = it.Disposition + " " + it.Reason
		}
		if want := map[string]string{"skill:win-only": "info other_os_only", "skill:both": "ask new"}; !reflect.DeepEqual(reasons, want) {
			t.Errorf("%s cache: sorted as %v, want %v", pass, reasons, want)
		}
	}
}
