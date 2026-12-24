package items

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The marker counts kept in the hash cache are made again when the marker
// expressions changed since (another markerSet), and only then.
func TestMarkerCountsAreRecountedForANewMarkerSet(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.claude, "skills", "win", skillFile)
	writeFile(t, path, "Run powershell, then setup.exe, then C:\\Tools\\x.\n")
	real := markCounts(normText("Run powershell, then setup.exe, then C:\\Tools\\x.\n"))

	c := loadHashCache(f.env)
	c.fileSum(path)
	if got := c.marks(path); !reflect.DeepEqual(got, real) {
		t.Fatalf("counts = %v, want %v", got, real)
	}
	c.save(true)

	rewrite := func(kv int) {
		t.Helper()
		file := filepath.Join(f.env.StateDir, hashCacheName)
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		entries := map[string]cachedFile{}
		if err := json.Unmarshal(data, &entries); err != nil {
			t.Fatal(err)
		}
		e, ok := entries[path]
		if !ok || e.KV != markerSet {
			t.Fatalf("cache entry = %+v, want it to carry marker set %d", e, markerSet)
		}
		e.K, e.KV = []int{0, 0}, kv // counts as another set of expressions made them
		entries[path] = e
		if data, err = json.Marshal(entries); err != nil {
			t.Fatal(err)
		}
		writeFile(t, file, string(data))
	}

	// The same marker set: the cached counts are trusted.
	rewrite(markerSet)
	c = loadHashCache(f.env)
	c.fileSum(path)
	if got := c.marks(path); !reflect.DeepEqual(got, []int{0, 0}) {
		t.Errorf("with the same marker set the file was read again: %v", got)
	}
	// An older marker set, or none: counted again.
	for _, kv := range []int{markerSet - 1, 0} {
		rewrite(kv)
		c = loadHashCache(f.env)
		c.fileSum(path)
		if got := c.marks(path); !reflect.DeepEqual(got, real) {
			t.Errorf("marker set %d: counts = %v, want a recount to %v", kv, got, real)
		}
		c.save(true)
	}
}
