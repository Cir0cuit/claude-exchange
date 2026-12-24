package mirror

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// limits lowers the archive limits for one test.
func limits(t *testing.T, bulk, note usage) {
	b, n := bulkMax, noteMax
	bulkMax, noteMax = bulk, note
	t.Cleanup(func() { bulkMax, noteMax = b, n })
}

func freeSpace(t *testing.T, n uint64) {
	old := diskFree
	diskFree = func(string) (uint64, error) { return n, nil }
	t.Cleanup(func() { diskFree = old })
}

func TestScratchUnit(t *testing.T) {
	for rel, want := range map[string][2]string{
		"s/12/scratchpad/a.py":                   {"s/12", "scratchpad/a.py"},
		"-home-alex/abc/tasks/x.output":          {"-home-alex/abc", "tasks/x.output"},
		"0123456789abcdef/12e9/scratchpad/q.png": {"0123456789abcdef/12e9", "scratchpad/q.png"},
		"uvcache/archive/x":                      {otherUnit, "uvcache/archive/x"},
		"a.py":                                   {otherUnit, "a.py"},
		"s/loose.txt":                            {otherUnit, "s/loose.txt"},
	} {
		if unit, rest := scratchUnit(rel); unit != want[0] || rest != want[1] {
			t.Errorf("scratchUnit(%q) = %q, %q, want %q", rel, unit, rest, want)
		}
	}
}

// Notes and scripts reach the archive; what a build made does not, whatever
// the folder is called.
func TestScratchLeavesOutBuilds(t *testing.T) {
	f := newFixture(t)
	pad := filepath.Join(f.scratch, "s", "1", "scratchpad")
	write(t, filepath.Join(pad, "make_images.py"), "print()")
	write(t, filepath.Join(pad, "report.md"), "r")
	write(t, filepath.Join(pad, "work", "bld-x", "CMakeCache.txt"), "c")
	write(t, filepath.Join(pad, "work", "bld-x", "gen", "moc.cpp"), "m")
	write(t, filepath.Join(pad, "work", "main.cpp"), "m")
	write(t, filepath.Join(pad, "work", "main.o"), "o")
	write(t, filepath.Join(pad, "home", ".claude.json"), "{}")
	write(t, filepath.Join(pad, "server.key"), "k")
	// The scratchpad itself is never left out, even when used as a build
	// folder or an environment.
	write(t, filepath.Join(pad, "pyvenv.cfg"), "v")

	rep := f.run(t, Options{})
	for key, want := range map[string]bool{
		"make_images.py": true, "report.md": true, "work/main.cpp": true, "pyvenv.cfg": true,
		"work/bld-x": false, "work/main.o": false, "home/.claude.json": false, "server.key": false,
	} {
		if got := f.has("scratch/s/1/scratchpad/" + key); got != want {
			t.Errorf("%s archived = %v, want %v", key, got, want)
		}
	}
	if why := rep.LeftOut.Folders["s/1/scratchpad/work/bld-x"]; why == "" {
		t.Errorf("the build folder is not reported: %+v", rep.LeftOut)
	}
	if got := ReadLeftOut(f.state); got.Summary() != rep.LeftOut.Summary() || got.Summary() == "" {
		t.Errorf("recorded %q, reported %q", got.Summary(), rep.LeftOut.Summary())
	}
	if !f.has("state/" + leftOutFile) {
		t.Error("other hosts cannot see what was left out")
	}
	if rep := f.run(t, Options{}); rep.Copied+rep.Deleted != 0 {
		t.Errorf("a second run wrote again: %+v", rep)
	}
}

func TestScratchLimitPerSession(t *testing.T) {
	limits(t, usage{1000, 100}, usage{100, 10})
	f := newFixture(t)
	pad := filepath.Join(f.scratch, "s", "1", "scratchpad")
	for i := range 30 {
		write(t, filepath.Join(pad, "tree", "deep", fmt.Sprintf("d%02d.bin", i)), strings.Repeat("x", 100))
	}
	write(t, filepath.Join(pad, "tool.py"), "print()")
	write(t, filepath.Join(f.scratch, "s", "2", "scratchpad", "other.bin"), "y")
	archived := func() int64 {
		size := int64(0)
		filepath.Walk(f.mirrored("scratch/s/1"), func(_ string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				size += info.Size()
			}
			return nil
		})
		return size
	}

	rep := f.run(t, Options{})
	if got := archived(); got > 1100 || got < 900 {
		t.Errorf("session 1 has %d bytes in the archive, limits 1000 and 100", got)
	}
	if !f.has("scratch/s/1/scratchpad/tool.py") || !f.has("scratch/s/2/scratchpad/other.bin") {
		t.Error("bulk data crowded out a script or another session")
	}
	if rep.LeftOut.OverLimit["s/1"] == 0 {
		t.Errorf("the limit is not reported: %+v", rep.LeftOut)
	}

	// Files that come and go must not add up past the limit, and a script
	// written late still gets in.
	for round := range 5 {
		os.RemoveAll(filepath.Join(pad, "tree"))
		write(t, filepath.Join(pad, "tree", fmt.Sprintf("r%d.bin", round)), strings.Repeat("z", 500))
		f.run(t, Options{})
	}
	write(t, filepath.Join(pad, "late.py"), "print()")
	f.run(t, Options{})
	if got := archived(); got > 1100 {
		t.Errorf("session 1 grew to %d bytes", got)
	}
	if !f.has("scratch/s/1/scratchpad/late.py") {
		t.Error("a script written after the limit was reached is missing")
	}
	// An archived file still gets its updates.
	write(t, filepath.Join(pad, "tool.py"), "print(1)")
	f.run(t, Options{})
	if got := read(t, f.mirrored("scratch/s/1/scratchpad/tool.py")); got != "print(1)" {
		t.Errorf("tool.py = %q", got)
	}
}

func TestScratchKeepsReserveFree(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.claude, "settings.json"), "{}")
	write(t, filepath.Join(f.scratch, "s", "1", "scratchpad", "a.py"), "print()")
	f.run(t, Options{})

	freeSpace(t, shareReserve+3)
	write(t, filepath.Join(f.claude, "CLAUDE.md"), "rules")
	write(t, filepath.Join(f.scratch, "s", "1", "scratchpad", "b.py"), "print()")
	rep := f.run(t, Options{})
	if f.has("scratch/s/1/scratchpad/b.py") || !f.has("claude/CLAUDE.md") || !f.has("scratch/s/1/scratchpad/a.py") {
		t.Error("with little space left, scratch must stop and the rest go on")
	}
	if !rep.LeftOut.LowSpace {
		t.Errorf("low space is not reported: %+v", rep.LeftOut)
	}
	freeSpace(t, shareReserve*2)
	if f.run(t, Options{}); !f.has("scratch/s/1/scratchpad/b.py") {
		t.Error("b.py was not copied once there was space")
	}
}

// size of what session 1 has in the archive.
func (f *fixture) archivedBytes(unit string) (size int64) {
	filepath.Walk(f.mirrored("scratch/"+unit), func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			size += info.Size()
		}
		return nil
	})
	return size
}

// Files that vanish go on counting, one that returns is not counted twice,
// and a copy that failed is not counted at all.
func TestScratchLimitCountsTheArchive(t *testing.T) {
	limits(t, usage{1000, 100}, usage{1000, 100})
	f := newFixture(t)
	pad := filepath.Join(f.scratch, "s", "1", "scratchpad")
	for i := range 5 {
		write(t, filepath.Join(pad, fmt.Sprintf("r%d.bin", i)), strings.Repeat("x", 900))
		f.run(t, Options{})
		os.RemoveAll(filepath.Join(f.scratch, "s"))
		f.run(t, Options{})
	}
	if got := f.archivedBytes("s/1"); got != 900 {
		t.Errorf("a folder emptied between syncs: %d bytes archived, limit 1000", got)
	}

	out := filepath.Join(f.scratch, "s", "2", "scratchpad", "out.bin")
	for i := range 6 {
		write(t, out, strings.Repeat(fmt.Sprint(i), 300))
		f.run(t, Options{})
		if got := read(t, f.mirrored("scratch/s/2/scratchpad/out.bin")); got[0] != byte('0'+i) {
			t.Errorf("round %d: the archive still holds version %c", i, got[0])
		}
		os.Remove(out)
		f.run(t, Options{})
	}

	if os.Geteuid() == 0 {
		return
	}
	grown := filepath.Join(f.scratch, "s", "3", "scratchpad", "g.bin")
	write(t, grown, "x")
	f.run(t, Options{})
	write(t, grown, strings.Repeat("y", 300))
	os.Chmod(grown, 0)
	for range 5 {
		f.run(t, Options{})
	}
	os.Chmod(grown, 0o644)
	if f.run(t, Options{}); f.archivedBytes("s/3") != 300 {
		t.Error("failed copies used up the limit")
	}
}

// A session that an earlier version archived far over the limit still gets its scripts.
func TestScratchAfterUpgrade(t *testing.T) {
	limits(t, usage{1 << 20, 1000}, usage{1 << 20, 1000})
	f := newFixture(t)
	pad := filepath.Join(f.scratch, "s", "1", "scratchpad")
	write(t, filepath.Join(pad, "tool.py"), "v1")
	for i := range 20 {
		write(t, filepath.Join(pad, "tree", fmt.Sprintf("%d.bin", i)), strings.Repeat("x", 100))
	}
	f.run(t, Options{})
	bulkMax, noteMax = usage{500, 10}, usage{500, 10}
	write(t, filepath.Join(pad, "tool.py"), "version 2")
	write(t, filepath.Join(pad, "notes.md"), "n")
	write(t, filepath.Join(pad, "more.bin"), "x")
	f.run(t, Options{})
	if read(t, f.mirrored("scratch/s/1/scratchpad/tool.py")) != "version 2" || !f.has("scratch/s/1/scratchpad/notes.md") {
		t.Error("old bulk data blocks scripts and notes")
	}
	if f.has("scratch/s/1/scratchpad/more.bin") {
		t.Error("more bulk data was archived over the limit")
	}
}

func TestScratchReserveOnVerify(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.scratch, "s", "1", "scratchpad", "a.py"), "print()")
	f.run(t, Options{})
	os.Remove(f.mirrored("scratch/s/1/scratchpad/a.py"))
	freeSpace(t, shareReserve)
	if rep := f.run(t, Options{Verify: true}); f.has("scratch/s/1/scratchpad/a.py") || !rep.LeftOut.LowSpace {
		t.Error("a missing copy was restored into the reserve")
	}
}

func TestScratchOutsideSessions(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"drive.py", "apptest/run.sh", "uv-py/share/terminfo/x.txt", "shot.png", "bundled-skills/2.1/a.md",
		"s/1/scratchpad/bundled-skills/a.md", "s/1/scratchpad/env/pyvenv.cfg", "s/1/scratchpad/env/mine.py", "s/1/scratchpad/env/bin/activate.sh"} {
		write(t, filepath.Join(f.scratch, filepath.FromSlash(p)), "x")
	}
	f.run(t, Options{})
	for key, want := range map[string]bool{
		"drive.py": true, "apptest/run.sh": true, "uv-py": false, "shot.png": false, "bundled-skills": false,
		"s/1/scratchpad/bundled-skills/a.md": true, "s/1/scratchpad/env/mine.py": true, "s/1/scratchpad/env/bin": false,
	} {
		if got := f.has("scratch/" + key); got != want {
			t.Errorf("%s archived = %v, want %v", key, got, want)
		}
	}
}

// Earlier copies of a note that shrinks count as notes, and the archived
// state of a file that grew over 2 MB still counts.
func TestScratchLimitCountsEarlierCopies(t *testing.T) {
	limits(t, usage{3 << 20, 100}, usage{1000, 100})
	f := newFixture(t)
	pad := filepath.Join(f.scratch, "s", "1", "scratchpad")
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range 20 {
		log := filepath.Join(pad, "out.log")
		write(t, log, strings.Repeat("x", 10+390*(i%2)))
		at = at.Add(time.Minute)
		if err := os.Chtimes(log, at, at); err != nil {
			t.Fatal(err)
		}
		f.run(t, Options{})
	}
	if got := f.archivedBytes("s/1"); got > 1000 {
		t.Errorf("a log that shrinks again and again: %d bytes, limit 1000", got)
	}
	for i := range 4 {
		data := filepath.Join(f.scratch, "s", "2", "scratchpad", fmt.Sprintf("%d.dat", i))
		write(t, data, strings.Repeat("x", 1900<<10))
		f.run(t, Options{})
		write(t, data, strings.Repeat("x", 2100<<10))
		f.run(t, Options{})
	}
	if got := f.archivedBytes("s/2"); got > 3<<20 {
		t.Errorf("files that grew over 2 MB: %d bytes, limit %d", got, 3<<20)
	}
}
