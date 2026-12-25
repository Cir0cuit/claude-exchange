package items

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// readPairs reads baseline.json as it is on disk.
func readPairs(t *testing.T, env *core.Env) map[string]pair {
	t.Helper()
	data, err := os.ReadFile(baselinePath(env))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var f baselineFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("baseline.json is not valid JSON: %v\n%s", err, data)
	}
	if f.V != 1 {
		t.Fatalf("baseline.json has v = %d", f.V)
	}
	return f.Pairs
}

func seenKeys(keys ...string) map[string]bool { return set(keys...) }

func TestBaselineSettle(t *testing.T) {
	f := newFixture(t)
	const key = "setting:model@windows"
	b := loadBaseline(f.env)
	if _, ok := b.get(key); ok {
		t.Fatal("a pair exists before anything was settled")
	}
	b.settle(key, "t1", "m1")
	b.settle("claude_md:rule@windows", "same", "same")
	b.settle("setting:empty@windows", "", "m") // an unknown hash is never a pair
	if p, ok := b.get(key); !ok || p.T != "t1" || p.M != "m1" {
		t.Fatalf("pair after settle = %+v, %v", p, ok)
	}
	if got := readPairs(t, f.env); got != nil {
		t.Fatalf("settle alone wrote the file: %v", got)
	}
	b.save(seenKeys(key, "claude_md:rule@windows"), true)

	// The file has the documented shape.
	data, _ := os.ReadFile(filepath.Join(f.env.StateDir, "baseline.json"))
	for _, want := range []string{`"v":1`, `"pairs":{`, `"setting:model@windows":{"t":"t1","m":"m1","at":"2026-12-19T10:00:00Z"}`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("baseline.json lacks %s:\n%s", want, data)
		}
	}
	if got := readPairs(t, f.env); len(got) != 2 {
		t.Errorf("pairs on disk = %v", got)
	}
	if core.LockHeld(f.env.StateDir, "baseline") {
		t.Error("the baseline lock is still held")
	}

	// Seeing the same pair again later changes nothing, not even the date,
	// and does not write.
	before, _ := os.Stat(baselinePath(f.env))
	old := time.Now().Add(-time.Hour)
	os.Chtimes(baselinePath(f.env), old, old)
	b = loadBaseline(f.env)
	b.now = b.now.Add(48 * time.Hour)
	b.settle(key, "t1", "m1")
	b.save(seenKeys(key, "claude_md:rule@windows"), true)
	after, _ := os.Stat(baselinePath(f.env))
	if !after.ModTime().Equal(old) || after.Size() != before.Size() {
		t.Error("an unchanged baseline was written again")
	}
	// Other hashes replace the pair, with the new date.
	b.settle(key, "t2", "m2")
	b.save(seenKeys(key, "claude_md:rule@windows"), true)
	if p := readPairs(t, f.env)[key]; p.T != "t2" || p.M != "m2" || p.At != "2026-12-21T10:00:00Z" {
		t.Errorf("replaced pair = %+v", p)
	}

	// A baseline that could not be made is harmless.
	var none *baseline
	none.settle(key, "a", "b")
	none.save(nil, true)
	if _, ok := none.get(key); ok {
		t.Error("a nil baseline has a pair")
	}
}

func TestBaselinePrune(t *testing.T) {
	f := newFixture(t)
	a, b, c := "setting:a@windows", "skill:b@windows", "setting:c@debian"
	bl := loadBaseline(f.env)
	bl.settle(a, "1", "1")
	bl.settle(b, "2", "2")
	bl.settle(c, "3", "3")
	bl.save(seenKeys(a, b, c), true)

	// A run that did not look at everything drops nothing.
	loadBaseline(f.env).save(seenKeys(a), false)
	if got := readPairs(t, f.env); len(got) != 3 {
		t.Fatalf("an incomplete run dropped pairs: %v", got)
	}
	// A complete run drops the pairs whose source entry is gone.
	loadBaseline(f.env).save(seenKeys(a, c), true)
	got := readPairs(t, f.env)
	if _, gone := got[b]; gone || len(got) != 2 {
		t.Fatalf("after a complete run: %v", got)
	}
	// A pair settled in this very run is kept even if seen does not name it.
	bl = loadBaseline(f.env)
	bl.settle(b, "4", "4")
	bl.save(seenKeys(a, c), true)
	if got := readPairs(t, f.env); len(got) != 3 {
		t.Errorf("a pair settled in this run was dropped: %v", got)
	}
}

func TestBaselineLostOrDamagedFile(t *testing.T) {
	const key = "setting:model@windows"
	damaged := map[string]string{
		"lost":            "",
		"cut off":         `{"v":1,"pairs":{"setting:model@windows":{"t":"t"`,
		"not JSON":        "garbage",
		"newer format":    `{"v":2,"pairs":{"setting:model@windows":{"t":"t","m":"m","at":"2026-12-19T10:00:00Z"}}}`,
		"without pairs":   `{"v":1}`,
		"pairs is a list": `{"v":1,"pairs":[]}`,
	}
	for name, content := range damaged {
		// After one save only: the copy that was written with it holds the
		// pair, and a damaged file is moved aside as soon as it is read.
		t.Run(name+", one save", func(t *testing.T) {
			f := newFixture(t)
			path := baselinePath(f.env)
			bl := loadBaseline(f.env)
			bl.settle(key, "t", "m")
			bl.save(seenKeys(key), true)
			if p := readPairs(t, f.env)[key]; p.T != "t" {
				t.Fatalf("not saved: %v", readPairs(t, f.env))
			}
			if name == "lost" {
				os.Remove(path)
			} else {
				writeFile(t, path, content)
			}
			bl = loadBaseline(f.env)
			if p, ok := bl.get(key); !ok || p.T != "t" || p.M != "m" {
				t.Errorf("the pair was lost with the file: %+v, %v", p, ok)
			}
			if name != "lost" {
				if kept, err := os.ReadFile(path + ".damaged"); err != nil || string(kept) != content {
					t.Errorf("the damaged file was not moved aside when it was read: %v", err)
				}
				// The file itself is whole again.
				if p := readPairs(t, f.env)[key]; p.T != "t" || p.M != "m" {
					t.Errorf("the file was not put back: %v", readPairs(t, f.env))
				}
			}
		})
		// The file and its copy both lost or damaged: nothing can be judged
		// "only this host changed it", and the next run repairs both.
		t.Run(name+", copy too", func(t *testing.T) {
			f := newFixture(t)
			path := baselinePath(f.env)
			bl := loadBaseline(f.env)
			bl.settle(key, "t", "m")
			bl.save(seenKeys(key), true)
			for _, p := range []string{path, path + ".bak"} {
				if name == "lost" {
					os.Remove(p)
				} else {
					writeFile(t, p, content)
				}
			}
			bl = loadBaseline(f.env)
			if _, ok := bl.get(key); ok {
				t.Error("a pair was read")
			}
			bl.settle(key, "t", "m")
			bl.save(seenKeys(key), true)
			if p := readPairs(t, f.env)[key]; p.T != "t" || p.M != "m" {
				t.Errorf("not repaired, pairs = %v", readPairs(t, f.env))
			}
			if pairs, state := readOneBaseline(path+".bak", f.env.Host, f.env.Home); state != baselineOK || pairs[key].T != "t" {
				t.Errorf("the copy was not repaired: state %d, %v", state, pairs)
			}
		})
	}
}

// The first save writes the copy too, and a file whose copy is missing gets
// it at the next run, also when nothing changed.
func TestBaselineHasACopyFromTheFirstSave(t *testing.T) {
	w := newWorld(t)
	w.settings("", obj{"foo": 1})
	w.settings("fedora", obj{"foo": 1})
	w.pass() // foo is settled: the first save
	path := baselinePath(w.env)
	main, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bak, err := os.ReadFile(path + ".bak"); err != nil || string(bak) != string(main) {
		t.Fatalf("after the first save the copy is not the file: %v", err)
	}
	w.settings("fedora", obj{"foo": 2})
	w.want("setting:foo", "info changed_there")
	// The file is lost before any second save.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w.want("setting:foo", "info changed_there")
	// Damaged: still information, and the damaged file is kept.
	writeFile(t, path, string(main[:len(main)/2]))
	w.want("setting:foo", "info changed_there")
	if kept, err := os.ReadFile(path + ".damaged"); err != nil || string(kept) != string(main[:len(main)/2]) {
		t.Errorf("the damaged file was not moved aside: %v", err)
	}
	// A file without its copy gets one, also when the run changes nothing.
	if err := os.Remove(path + ".bak"); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if _, state := readOneBaseline(path+".bak", w.env.Host, w.env.Home); state != baselineOK {
		t.Errorf("the copy was not written again (state %d)", state)
	}
}

func TestBaselineConcurrentSaves(t *testing.T) {
	f := newFixture(t)
	k1, k2 := "setting:one@windows", "setting:two@windows"
	reset := func(content map[string]pair) {
		t.Helper()
		data, _ := json.Marshal(baselineFile{V: 1, Pairs: content})
		writeFile(t, baselinePath(f.env), string(data))
	}
	at := func(hours int) time.Time { return f.env.Now().Add(time.Duration(hours) * time.Hour) }

	// Two runs read the same file and each learns something else.
	reset(map[string]pair{})
	a, b := loadBaseline(f.env), loadBaseline(f.env)
	a.settle(k1, "t1", "m1")
	b.settle(k2, "t2", "m2")
	a.save(seenKeys(k1), false)
	b.save(seenKeys(k2), false)
	if got := readPairs(t, f.env); got[k1].T != "t1" || got[k2].T != "t2" {
		t.Errorf("one run's pair was lost: %v", got)
	}

	// What a run saw earlier never replaces what another run saw later,
	// whichever saves last. (An old pair that came back could match the
	// other host's content again and hide a change they made.)
	for _, order := range []string{"old saves last", "new saves last"} {
		reset(map[string]pair{})
		older, newer := loadBaseline(f.env), loadBaseline(f.env)
		older.now, newer.now = at(1), at(2)
		older.settle(k1, "t-old", "m-old")
		newer.settle(k1, "t-new", "m-new")
		if order == "old saves last" {
			newer.save(seenKeys(k1), true)
			older.save(seenKeys(k1), true)
		} else {
			older.save(seenKeys(k1), true)
			newer.save(seenKeys(k1), true)
		}
		if p := readPairs(t, f.env)[k1]; p.T != "t-new" || p.M != "m-new" {
			t.Errorf("%s: pair = %+v, want the newer one", order, p)
		}
	}

	// A complete run that did not see an entry does not drop the pair when
	// another run settled it again meanwhile.
	reset(map[string]pair{k1: {T: "t1", M: "m1", At: "2026-12-19T10:00:00Z"}, k2: {T: "t2", M: "m2", At: "2026-12-19T10:00:00Z"}})
	slow, fast := loadBaseline(f.env), loadBaseline(f.env)
	fast.now = at(1)
	fast.settle(k1, "t1b", "m1b")
	fast.save(seenKeys(k1, k2), true)
	slow.save(seenKeys(), true) // saw neither entry
	got := readPairs(t, f.env)
	if p := got[k1]; p.T != "t1b" {
		t.Errorf("a pair settled meanwhile was dropped or replaced: %v", got)
	}
	if _, kept := got[k2]; kept {
		t.Errorf("an untouched pair of a vanished entry was kept: %v", got)
	}

	// Many runs at once: the file stays valid and every pair in it is one
	// that a run really saw (its two hashes belong together).
	reset(map[string]pair{})
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				bl := loadBaseline(f.env)
				bl.now = at(g*10 + i)
				own := fmt.Sprintf("setting:own-%d@windows", g)
				bl.settle(own, fmt.Sprintf("t-%d-%d", g, i), fmt.Sprintf("m-%d-%d", g, i))
				bl.settle("setting:shared@windows", fmt.Sprintf("t-%d-%d", g, i), fmt.Sprintf("m-%d-%d", g, i))
				bl.save(seenKeys(own, "setting:shared@windows"), false)
			}
		}(g)
	}
	wg.Wait()
	got = readPairs(t, f.env)
	if len(got) == 0 {
		t.Error("nothing was saved")
	}
	for k, p := range got {
		if strings.TrimPrefix(p.T, "t-") != strings.TrimPrefix(p.M, "m-") || !strings.HasPrefix(p.T, "t-") {
			t.Errorf("%s holds a pair nobody saw: %+v", k, p)
		}
	}
	if core.LockHeld(f.env.StateDir, "baseline") {
		t.Error("the baseline lock is still held")
	}
}

func TestBaselineSaveIsBestEffort(t *testing.T) {
	f := newFixture(t)
	const key = "setting:model@windows"
	unlock, err := core.Lock(f.env.StateDir, "baseline")
	if err != nil {
		t.Fatal(err)
	}
	bl := loadBaseline(f.env)
	bl.settle(key, "t", "m")
	start := time.Now()
	bl.save(seenKeys(key), true) // another process holds the lock: gives up
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("save waited %v for the lock", took)
	}
	if got := readPairs(t, f.env); got != nil {
		t.Errorf("saved without the lock: %v", got)
	}
	unlock()
	bl.save(seenKeys(key), true)
	if got := readPairs(t, f.env); got[key].T != "t" {
		t.Errorf("after the lock was released: %v", got)
	}
}

// Diff records every pair it sees settled, without changing what it lists.
func TestDiffSettlesBaseline(t *testing.T) {
	f := newFixture(t)
	f.local("settings.json", `{"model": "opus", "theme": "dark"}`)
	f.local("CLAUDE.md", "# Local heading\nSame body.\n\n# Adapted\nLocal text.\n")
	f.mirror("windows", "settings.json", `{"model": "opus", "theme": "light", "effortLevel": "high"}`)
	f.mirror("windows", "CLAUDE.md", "# Their heading\nSame body.\n\n# Adapted\nTheir text.\n")
	mine, _ := claudeMDEntries(side{env: f.env, dir: f.claude})
	theirs, _ := claudeMDEntries(side{env: f.env, dir: f.env.ClaudeDirOf("windows")})
	if len(mine) != 2 || len(theirs) != 2 {
		t.Fatalf("sections: %d here, %d there", len(mine), len(theirs))
	}
	// windows took this host's "Adapted" section and adapted it.
	writeFile(t, filepath.Join(f.share, "hosts", "windows", "state", "decisions.json"),
		`{"claude_md:adapted@fedora": {"decision": "merged", "hash": "`+mine[1].hash+`", "at": "2026-12-18T10:00:00Z", "note": ""}}`)

	list := f.diff(Filter{})
	if got := ids(list); len(got) != 3 {
		t.Fatalf("items = %v, want the adapted section, theme and effortLevel", got)
	}
	pairs := readPairs(t, f.env)
	model := canonHash("opus")
	want := map[string]pair{
		"setting:model@windows":                   {T: model, M: model},
		"claude_md:" + theirs[0].key + "@windows": {T: theirs[0].hash, M: theirs[0].hash}, // same body under another heading
		"claude_md:adapted@windows":               {T: theirs[1].hash, M: mine[1].hash},   // adapted there
	}
	if len(pairs) != len(want) {
		t.Errorf("pairs = %v", pairs)
	}
	for k, w := range want {
		if p := pairs[k]; p.T != w.T || p.M != w.M || p.At != "2026-12-19T10:00:00Z" {
			t.Errorf("%s = %+v, want t %s m %s", k, p, w.T, w.M)
		}
	}
	if theirs[1].hash == mine[1].hash {
		t.Fatal("the adapted section does not differ")
	}
	// What the list shows is what it showed without a baseline.
	got := byID(list)
	if a := got["claude_md:adapted@windows"]; a.Class != ClassOSSpecific || !strings.Contains(a.Note, "adapted it there") {
		t.Errorf("adapted section = %+v", a)
	}
	if th := got["setting:theme@windows"]; th.Status != StatusDiffers || th.Class != ClassPortable {
		t.Errorf("theme = %+v", th)
	}

	// The entry disappears on windows. A run for one host is not complete
	// and keeps the pair; a full run keeps it too, because this host still
	// has the entry.
	f.mirror("windows", "settings.json", `{"theme": "light", "effortLevel": "high"}`)
	if _, err := Diff(f.env, Filter{Hosts: []string{"windows"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Find(f.env, "setting:theme", "windows"); err != nil {
		t.Fatal(err)
	}
	if _, ok := readPairs(t, f.env)["setting:model@windows"]; !ok {
		t.Error("a partial run dropped a pair")
	}
	// A mirror that cannot be read is not a mirror without entries.
	f.mirror("windows", "settings.json", `{"theme": `)
	f.diff(Filter{})
	if _, ok := readPairs(t, f.env)["setting:model@windows"]; !ok {
		t.Error("an unreadable mirror dropped a pair")
	}
	f.mirror("windows", "settings.json", `{"theme": "light", "effortLevel": "high"}`)
	// Asking for one kind still looks at every kind of every host.
	f.diff(Filter{Kinds: []string{KindSetting}})
	pairs = readPairs(t, f.env)
	if _, ok := pairs["setting:model@windows"]; !ok || len(pairs) != 3 {
		t.Errorf("after a full run: %v", pairs)
	}
	// Gone here too, it is dropped a day later.
	f.hostInfo("windows", "windows", "wu", `C:\Users\wu`)
	f.local("settings.json", `{"theme": "dark"}`)
	f.diff(Filter{})
	if p, ok := readPairs(t, f.env)["setting:model@windows"]; !ok || p.M != "" {
		t.Errorf("right after it is gone on both: %+v, %v", p, ok)
	}
	later := f.env.Now().Add(25 * time.Hour)
	t.Setenv("CLAUDE_EXCHANGE_NOW", later.Format(time.RFC3339))
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	env.OS = f.env.OS
	f.env = env
	f.diff(Filter{})
	if pairs := readPairs(t, f.env); len(pairs) != 2 {
		t.Errorf("a day later: %v", pairs)
	}
}

func TestMemoryHasNoBaseline(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "projects/C--Users-wu/memory/fact.md", "---\ndescription: A fact\n---\nsame body\n")
	writeFile(t, filepath.Join(f.share, "memory", "fact.md"), "---\ndescription: A fact\n---\nsame body\n")
	if list := f.diff(Filter{Kinds: []string{KindMemory}}); len(list) != 0 {
		t.Fatalf("items = %v", ids(list))
	}
	if got := readPairs(t, f.env); got != nil {
		t.Errorf("memory notes wrote a baseline: %v", got)
	}
}

// A lost or damaged baseline.json is read from the generation before it, so
// "changed on the other host since both were the same" stays one line of
// information. A damaged file is moved aside, not overwritten.
func TestBaselineKeepsThePreviousGeneration(t *testing.T) {
	setup := func(t *testing.T) (*world, string) {
		w := newWorld(t)
		w.settings("", obj{"foo": 1})
		w.settings("fedora", obj{"foo": 1})
		w.pass() // foo is settled
		// A second save, so that the generation with foo becomes the .bak.
		w.settings("", obj{"foo": 1, "bar": true})
		w.settings("fedora", obj{"foo": 1, "bar": true})
		w.pass()
		path := filepath.Join(w.env.StateDir, "baseline.json")
		if _, err := os.Stat(path + ".bak"); err != nil {
			t.Fatalf("no previous generation was kept: %v", err)
		}
		w.settings("fedora", obj{"foo": 2, "bar": true})
		w.want("setting:foo", "info changed_there")
		return w, path
	}
	t.Run("lost", func(t *testing.T) {
		w, path := setup(t)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		w.want("setting:foo", "info changed_there")
		w.want("setting:foo", "info changed_there") // and after the file was written again
	})
	t.Run("damaged", func(t *testing.T) {
		w, path := setup(t)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		cut := data[:len(data)/2]
		writeFile(t, path, string(cut))
		w.want("setting:foo", "info changed_there")
		if kept, err := os.ReadFile(path + ".damaged"); err != nil || string(kept) != string(cut) {
			t.Errorf("the damaged file was not moved aside as it was: %v", err)
		}
		if _, ok := readPairs(t, w.env)["setting:foo@fedora"]; !ok {
			t.Error("the new baseline.json lacks the pair of the previous generation")
		}
		w.want("setting:foo", "info changed_there")
	})
}

// A baseline.json of another host (a state folder copied between hosts or
// users) is not used: it would hide items for a reason that never held
// here.
func TestBaselineOfAnotherHostIsIgnored(t *testing.T) {
	w := newWorld(t)
	w.local("CLAUDE.md", "# Rule X\nThis host's own wording.\n")
	w.mirror("fedora", "CLAUDE.md", "# Rule X\nThe wording of fedora.\n")
	it := w.want("claude_md:rule-x", "ask text_differs")
	// A file that claims the pair was settled with fedora's present text,
	// written for another host.
	foreign := baselineFile{V: baselineVersion, Host: "gamma", Home: w.env.Home, Pairs: map[string]pair{
		"claude_md:rule-x@fedora": {T: it.Hash, M: "0000000000000000", At: "2026-12-18T10:00:00Z"},
	}}
	data, err := json.Marshal(foreign)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(w.env.StateDir, "baseline.json")
	writeFile(t, path, string(data))
	w.want("claude_md:rule-x", "ask text_differs")
	// The same file written for this host would hide it: the host name is
	// what makes the difference.
	foreign.Host = w.env.Host
	data, _ = json.Marshal(foreign)
	writeFile(t, path, string(data))
	w.want("claude_md:rule-x", "hidden changed_here")
	// Another home folder is another installation too.
	foreign.Home = "/home/someone-else"
	data, _ = json.Marshal(foreign)
	writeFile(t, path, string(data))
	w.want("claude_md:rule-x", "ask text_differs")
}
