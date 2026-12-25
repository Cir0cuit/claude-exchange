package items

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// The baseline remembers, for every item of another host, the two hashes at
// the last moment the item was settled: equal on both hosts, or adapted on
// the other host from this one's version. It is the only way to tell "this
// host changed it since" from "the other host changed it since". It lives in
// <state dir>/baseline.json and is never mirrored.
//
// A pair is only ever written from a state that was really seen. The file
// names the host and the home folder it was written for; a file of another
// host (a copied state folder) is not used. The generation before the last
// save is kept as baseline.json.bak (after the first save: a copy of the
// file itself) and is read when the file itself is missing or damaged. A
// damaged file is moved aside as baseline.json.damaged as soon as it is
// read, and never overwritten.
//
// A pair outlives the item on the other host as long as this host has the
// item: it is what a removal there is seen by (removed.go).
//
// Without a pair nothing is ever hidden as "only this host changed it". What
// is lost with it: a text that this host changed on purpose is asked once
// more, and an item that exists here and changed on the other host is no
// longer one line of information ("changed there since both were the
// same") but out of sight as "already here". An item that was removed on
// the other host is not noticed.

const baselineVersion = 1

// pair is the settled state of one item of one other host.
type pair struct {
	T  string `json:"t"`  // their hash
	M  string `json:"m"`  // this host's hash; "" once the item is gone on both hosts
	At string `json:"at"` // when it was seen, RFC 3339
	// Gone is when the item was first seen to be gone on the other host.
	Gone string `json:"gone,omitempty"`
}

type baselineFile struct {
	V     int             `json:"v"`
	Host  string          `json:"host"`
	Home  string          `json:"home"`
	Pairs map[string]pair `json:"pairs"`
}

type baseline struct {
	path     string
	host     string // the host and home folder the file is written for
	home     string
	stateDir string
	now      time.Time
	pairs    map[string]pair // as read, plus what this run settled
	loaded   map[string]pair // as read
	changed  map[string]bool // keys this run settled with other hashes
}

func baselinePath(env *core.Env) string {
	return filepath.Join(env.StateDir, "baseline.json")
}

// Results of reading one baseline file.
const (
	baselineOK      = iota // read; pairs holds its pairs
	baselineMissing        // there is no such file
	baselineDamaged        // it does not parse, or has another format
	baselineForeign        // it was written for another host or home folder
)

// readOneBaseline reads the pairs of one baseline file written for host and
// home.
func readOneBaseline(path, host, home string) (map[string]pair, int) {
	data, err := core.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, baselineMissing
	}
	var f baselineFile
	if err != nil || json.Unmarshal(data, &f) != nil || f.V != baselineVersion || f.Pairs == nil {
		return nil, baselineDamaged
	}
	if f.Host != host || f.Home != home {
		return nil, baselineForeign
	}
	return f.Pairs, baselineOK
}

// readBaselineFile reads the pairs of the baseline at path, written for
// host and home: from the file itself, or, when that is missing or damaged,
// from the generation before it (path + ".bak"). Anything else is empty.
// fromMain reports whether the file itself was read.
func readBaselineFile(path, host, home string) (pairs map[string]pair, fromMain bool, state int) {
	pairs, state = readOneBaseline(path, host, home)
	if state == baselineOK {
		return pairs, true, state
	}
	if state != baselineForeign {
		if old, oldState := readOneBaseline(path+".bak", host, home); oldState == baselineOK {
			return old, false, state
		}
	}
	return map[string]pair{}, false, state
}

// loadBaseline reads <state dir>/baseline.json. A file that cannot be read
// is moved aside at once.
func loadBaseline(env *core.Env) *baseline {
	loaded, _, state := readBaselineFile(baselinePath(env), env.Host, env.Home)
	b := &baseline{
		path:     baselinePath(env),
		host:     env.Host,
		home:     env.Home,
		stateDir: env.StateDir,
		now:      env.Now(),
		loaded:   loaded,
		changed:  map[string]bool{},
	}
	if state == baselineDamaged {
		b.setAsideDamaged()
	}
	b.pairs = make(map[string]pair, len(b.loaded))
	for k, p := range b.loaded {
		b.pairs[k] = p
	}
	return b
}

// get returns the settled pair of key ("<id>@<host>"); one that is gone on
// both hosts settles nothing.
func (b *baseline) get(key string) (pair, bool) {
	if b == nil {
		return pair{}, false
	}
	p, ok := b.pairs[key]
	return p, ok && p.M != ""
}

// settle records that key was just seen settled with these two hashes. A
// pair that already holds them is left as it is, date included.
func (b *baseline) settle(key, theirs, mine string) {
	if b == nil || theirs == "" || mine == "" {
		return
	}
	if p, ok := b.pairs[key]; ok && p.T == theirs && p.M == mine && p.Gone == "" {
		return
	}
	b.pairs[key] = pair{T: theirs, M: mine, At: b.now.UTC().Format(time.RFC3339)}
	b.changed[key] = true
}

// goneThere notes that the item of a pair is gone on the other host. When it
// comes back, the pair gets a new date.
func (b *baseline) goneThere(key string) {
	if p := b.pairs[key]; p.Gone == "" && p.M != "" {
		p.Gone = b.now.UTC().Format(time.RFC3339)
		b.pairs[key] = p
		b.changed[key] = true
	}
}

// keepGone is how long a pair is kept after its item is gone on both hosts.
const keepGone = 24 * time.Hour

// goneHere notes that the item of a pair is gone on both hosts and reports
// whether the pair is still to be kept.
func (b *baseline) goneHere(key string) (keep bool) {
	p := b.pairs[key]
	if p.M == "" {
		return newerThan(p.At, b.now.Add(-keepGone).UTC().Format(time.RFC3339))
	}
	now := b.now.UTC().Format(time.RFC3339)
	b.pairs[key] = pair{T: p.T, At: now, Gone: now}
	b.changed[key] = true
	return true
}

// Waiting for the baseline lock: short, because saving is best effort and a
// session start must not hang on it.
const (
	baselineLockTries = 8
	baselineLockWait  = 15 * time.Millisecond
)

// lock takes the lock "baseline", waiting a short while for another run.
// ok is false when it could not be taken.
func (b *baseline) lock() (unlock func(), ok bool) {
	for try := 0; ; try++ {
		unlock, err := core.Lock(b.stateDir, "baseline")
		if err == nil {
			return unlock, true
		}
		if !errors.Is(err, core.ErrLocked) || try+1 >= baselineLockTries {
			return nil, false
		}
		time.Sleep(baselineLockWait)
	}
}

// setAsideDamaged moves a baseline.json that cannot be read to
// baseline.json.damaged, so that it is kept for a look, and puts the
// generation before it back in its place when there is one. It looks again
// under the lock: another run may have repaired the file meanwhile. Best
// effort.
func (b *baseline) setAsideDamaged() {
	unlock, ok := b.lock()
	if !ok {
		return
	}
	defer unlock()
	if _, state := readOneBaseline(b.path, b.host, b.home); state != baselineDamaged {
		return
	}
	if os.Rename(b.path, b.path+".damaged") != nil {
		return
	}
	if _, state := readOneBaseline(b.path+".bak", b.host, b.home); state == baselineOK {
		if data, err := core.ReadFile(b.path + ".bak"); err == nil {
			_ = core.AtomicWrite(b.path, data, 0o644)
		}
	}
}

// save writes the baseline when this run changed it, under the lock
// "baseline", and keeps the generation before it as baseline.json.bak. seen holds the keys of every source entry this run looked at;
// complete means every host and every kind was looked at, so pairs whose
// source entry is gone can be dropped. It is best effort: when it fails, the
// next run settles the same pairs again.
//
// Only this run's own changes are applied to the file as it is at that
// moment, so two runs saving at once lose nothing, and a run that looked
// earlier never replaces what another run saw later.
func (b *baseline) save(seen map[string]bool, complete bool) {
	if b == nil {
		return
	}
	var gone []string
	if complete {
		for k := range b.loaded {
			if !seen[k] && !b.changed[k] {
				gone = append(gone, k)
			}
		}
	}
	// Of the file and its copy one can be missing (the file was lost, or an
	// earlier build wrote it without a copy). It is written again now, also
	// when nothing changed.
	oneMissing := false
	if len(b.loaded) > 0 {
		for _, p := range []string{b.path, b.path + ".bak"} {
			if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
				oneMissing = true
			}
		}
	}
	if len(b.changed) == 0 && len(gone) == 0 && !oneMissing {
		return
	}
	unlock, ok := b.lock()
	if !ok {
		return
	}
	defer unlock()

	cur, fromMain, state := readBaselineFile(b.path, b.host, b.home)
	switch {
	case fromMain:
		// Keep the generation that is about to be replaced.
		if data, err := core.ReadFile(b.path); err == nil {
			_ = core.AtomicWrite(b.path+".bak", data, 0o644)
		}
	case state == baselineDamaged:
		// Never overwrite a file that cannot be read: it is moved aside.
		_ = os.Rename(b.path, b.path+".damaged")
	}
	dirty := !fromMain && len(cur) > 0 // the pairs of the older generation come back
	for k := range b.changed {
		mine := b.pairs[k]
		if theirs, ok := cur[k]; ok && (theirs == mine || newerThan(theirs.At, mine.At)) {
			continue
		}
		cur[k] = mine
		dirty = true
	}
	for _, k := range gone {
		// Dropped only when nobody settled it again meanwhile.
		if p, ok := cur[k]; ok && p == b.loaded[k] {
			delete(cur, k)
			dirty = true
		}
	}
	if !dirty {
		return
	}
	data, err := json.Marshal(baselineFile{V: baselineVersion, Host: b.host, Home: b.home, Pairs: cur})
	if err != nil {
		return
	}
	data = append(data, '\n')
	if core.AtomicWrite(b.path, data, 0o644) != nil {
		return
	}
	// The first save has no generation before it. Its copy holds the same
	// pairs, so that losing or damaging the file itself loses nothing.
	if _, state := readOneBaseline(b.path+".bak", b.host, b.home); state != baselineOK {
		_ = core.AtomicWrite(b.path+".bak", data, 0o644)
	}
}

// newerThan reports whether the RFC 3339 time a is later than b; a time
// that cannot be read is never newer.
func newerThan(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339, a)
	tb, errB := time.Parse(time.RFC3339, b)
	if errA != nil {
		return false
	}
	return errB != nil || ta.After(tb)
}
