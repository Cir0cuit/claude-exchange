package remote

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func f(size, mtime int64) File { return File{Size: size, Mtime: mtime} }

// exact is a file on this side, or in the state, with its time in nanoseconds.
func exact(size, sec, nanos int64) File {
	return File{Size: size, Mtime: sec, Nanos: sec*1_000_000_000 + nanos}
}

// steps writes a shared plan as "act path [copy]".
func steps(p SharedPlan) []string {
	out := []string{}
	for _, c := range p.Changes {
		s := string(c.Act) + " " + c.Path
		if c.Copy != "" {
			s += " -> " + c.Copy
		}
		out = append(out, s)
	}
	return out
}

func TestPlanShared(t *testing.T) {
	old, new, newer := f(10, 1000), f(11, 5000), f(12, 9000)
	const p = "memory/a.md"
	one := func(x File) Listing { return Listing{p: x} }
	// The stamps are of the seconds 1000, 5000 and 9000 after 1970.
	const at1000, at5000 = "19700101-001640", "19700101-012320"
	tests := []struct {
		name              string
		here, there, base Listing
		lost              map[string]bool
		oddHere, oddThere map[string]bool
		same              map[string]bool
		want              []string
		wantBase          Listing
		check             []string
		links             []Link
	}{
		{name: "nothing anywhere", want: []string{}, wantBase: Listing{}},
		{name: "first sync, server empty", here: one(old), want: []string{"push " + p}, wantBase: Listing{}},
		{name: "first sync, server full", there: one(old), want: []string{"fetch " + p}, wantBase: Listing{}},
		{name: "first sync, both have it", here: one(old), there: one(old), want: []string{}, wantBase: one(old)},
		{name: "times within the slack", here: one(f(10, 1000)), there: one(f(10, 1002)), want: []string{}, wantBase: one(f(10, 1002))},
		{name: "equal size and time, other content, counts as equal", here: one(old), there: one(old), base: one(old),
			same: map[string]bool{p: false}, want: []string{}, wantBase: one(old)},
		{name: "changed here", here: one(new), there: one(old), base: one(old), want: []string{"push " + p}, wantBase: one(old)},
		{name: "changed there", here: one(old), there: one(new), base: one(old), want: []string{"fetch " + p}, wantBase: one(old)},
		{name: "changed here to an older time (clock behind)", here: one(f(11, 500)), there: one(old), base: one(old),
			want: []string{"push " + p}, wantBase: one(old)},
		{name: "changed there with a clock far ahead", here: one(old), there: one(f(11, 99999999)), base: one(old),
			want: []string{"fetch " + p}, wantBase: one(old)},
		{name: "deleted here", there: one(old), base: one(old), want: []string{"trash there " + p}, wantBase: one(old)},
		{name: "deleted there", here: one(old), base: one(old), want: []string{"trash here " + p}, wantBase: one(old)},
		{name: "deleted on both sides", base: one(old), want: []string{}, wantBase: Listing{}},
		{name: "deleted here, changed there", there: one(new), base: one(old), want: []string{"fetch " + p}, wantBase: one(old)},
		{name: "deleted there, changed here", here: one(new), base: one(old), want: []string{"push " + p}, wantBase: one(old)},
		{name: "changed on both, ours newer", here: one(newer), there: one(new), base: one(old),
			want: []string{"keep here " + p + " -> .conflicts/" + p + ".server." + at5000}, wantBase: one(old)},
		{name: "changed on both, theirs newer", here: one(new), there: one(newer), base: one(old),
			want: []string{"keep there " + p + " -> .conflicts/" + p + ".fedora." + at5000}, wantBase: one(old)},
		{name: "changed on both to the same", here: one(new), there: one(new), base: one(old), same: map[string]bool{p: true},
			want: []string{}, wantBase: one(new)},
		{name: "changed on both, same size and time, content unknown", here: one(new), there: one(new), base: one(old),
			want: []string{"keep there " + p + " -> .conflicts/" + p + ".fedora." + at5000}, wantBase: one(old), check: []string{p}},
		{name: "edited here right after the last sync", here: one(exact(10, 1001, 5)), there: one(old), base: one(exact(10, 1000, 0)),
			same: map[string]bool{p: false}, want: []string{"push " + p}, wantBase: one(exact(10, 1000, 0))},
		{name: "edited there right after the last sync", here: one(exact(10, 1000, 0)), there: one(f(10, 1001)), base: one(exact(10, 1000, 0)),
			same: map[string]bool{p: false}, want: []string{"fetch " + p}, wantBase: one(exact(10, 1000, 0))},
		{name: "a time that a file system rounded", here: one(exact(10, 1000, 0)), there: one(f(10, 1001)), base: Listing{p: {10, 1001, 1000_000000007, false}},
			same: map[string]bool{p: true}, want: []string{}, wantBase: Listing{p: {10, 1001, 1000_000000000, false}}},
		{name: "no base, both differ", here: one(old), there: one(new),
			want: []string{"keep there " + p + " -> .conflicts/" + p + ".fedora." + at1000}, wantBase: Listing{}},
		{name: "same size, other time, content unknown", here: one(f(10, 9000)), there: one(f(10, 5000)),
			want: []string{"keep here " + p + " -> .conflicts/" + p + ".server." + at5000}, wantBase: Listing{}, check: []string{p}},
		{name: "same size, other time, same content", here: one(f(10, 9000)), there: one(f(10, 5000)),
			same: map[string]bool{p: true}, want: []string{"touch " + p}, wantBase: Listing{}},
		{name: "area folder lost, files only there", there: one(old), base: one(old), lost: map[string]bool{"memory": true},
			want: []string{"fetch " + p}, wantBase: Listing{}},
		{name: "area folder lost, files only here", here: one(old), base: one(old), lost: map[string]bool{"memory": true},
			want: []string{"push " + p}, wantBase: Listing{}},
		{name: "conflicts folder removed here", there: Listing{".conflicts/x": old}, base: Listing{".conflicts/x": old},
			want: []string{"trash there .conflicts/x"}, wantBase: Listing{".conflicts/x": old}},
		{name: "replaced by a link here", there: one(old), base: one(old), oddHere: map[string]bool{p: true},
			want: []string{}, wantBase: one(old), links: []Link{{p, true}}},
		{name: "its folder replaced by a link there", here: Listing{"tools/t/a": old, "tools/t/b": new}, base: Listing{"tools/t/a": old},
			oddThere: map[string]bool{"tools/t": true}, want: []string{}, wantBase: Listing{"tools/t/a": old}, links: []Link{{"tools/t", false}}},
		{name: "a link that stands for nothing", here: one(old), there: one(old), base: one(old), oddHere: map[string]bool{"memory/l": true},
			want: []string{}, wantBase: one(old)},
		{name: "inbox log changed on both", here: Listing{"inbox/w/.log": new}, there: Listing{"inbox/w/.log": newer},
			want: []string{"merge inbox/w/.log"}, wantBase: Listing{}},
		{name: "a log elsewhere is an ordinary file", here: Listing{"inbox/w/d/.log": new}, there: Listing{"inbox/w/d/.log": newer},
			want: []string{"keep there inbox/w/d/.log -> .conflicts/inbox/w/d/.log.fedora." + at5000}, wantBase: Listing{}},
		{name: "exchange.json is one of the shared files", here: Listing{"exchange.json": new}, there: Listing{"exchange.json": old},
			base: Listing{"exchange.json": old}, want: []string{"push exchange.json"}, wantBase: Listing{"exchange.json": old}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PlanShared(SharedInput{Host: "fedora", Here: tt.here, There: tt.there, Base: tt.base,
				Lost: tt.lost, OddHere: tt.oddHere, OddThere: tt.oddThere, Same: tt.same})
			if !reflect.DeepEqual(got.Links, tt.links) {
				t.Errorf("links = %v, want %v", got.Links, tt.links)
			}
			if s := steps(got); !reflect.DeepEqual(s, tt.want) {
				t.Errorf("steps = %q, want %q", s, tt.want)
			}
			if !reflect.DeepEqual(got.Base, tt.wantBase) {
				t.Errorf("base = %v, want %v", got.Base, tt.wantBase)
			}
			if !reflect.DeepEqual(got.Check, tt.check) {
				t.Errorf("check = %v, want %v", got.Check, tt.check)
			}
		})
	}
}

func TestPlanSharedClash(t *testing.T) {
	got := PlanShared(SharedInput{Host: "h", Here: Listing{"tools/a": f(1, 1)}, There: Listing{"tools/a/b": f(1, 1)}})
	if len(got.Changes) != 0 || !reflect.DeepEqual(got.Clash, []string{"tools/a", "tools/a/b"}) {
		t.Errorf("plan = %+v", got)
	}
}

// Whatever two sides did, after the plan both have the same files, and every
// version that was new on a side is still there: at its place or as a copy.
func TestPlanSharedNeverLosesAChange(t *testing.T) {
	versions := []*File{nil, {Size: 1, Mtime: 100}, {Size: 2, Mtime: 200}, {Size: 3, Mtime: 300}}
	const p = "memory/a.md"
	side := func(v *File) Listing {
		if v == nil {
			return Listing{}
		}
		return Listing{p: *v}
	}
	for _, b := range versions {
		for _, h := range versions {
			for _, th := range versions {
				name := fmt.Sprintf("base=%v here=%v there=%v", b, h, th)
				plan := PlanShared(SharedInput{Host: "h", Here: side(h), There: side(th), Base: side(b)})
				here, there := side(h), side(th)
				for _, c := range plan.Changes {
					switch c.Act {
					case ActPush:
						there[p] = *c.Here
					case ActFetch:
						here[p] = *c.There
					case ActTrashHere:
						delete(here, p)
					case ActTrashThere:
						delete(there, p)
					case ActKeepHere:
						here[c.Copy], there[c.Copy], there[p] = *c.There, *c.There, *c.Here
					case ActKeepThere:
						here[c.Copy], there[c.Copy], here[p] = *c.Here, *c.Here, *c.There
					default:
						t.Fatalf("%s: act %q", name, c.Act)
					}
				}
				if !reflect.DeepEqual(here, there) {
					t.Errorf("%s: sides differ: %v and %v", name, here, there)
				}
				for _, v := range []*File{h, th} {
					if v == nil || (b != nil && *v == *b) {
						continue
					}
					found := false
					for _, x := range here {
						found = found || x == *v
					}
					if !found {
						t.Errorf("%s: %v is lost, left is %v", name, *v, here)
					}
				}
				// A second plan from the result has nothing to do.
				if again := PlanShared(SharedInput{Host: "h", Here: here, There: there, Base: here}); len(again.Changes) != 0 {
					t.Errorf("%s: second plan %v", name, steps(again))
				}
			}
		}
	}
}

func TestMergeLogs(t *testing.T) {
	a := "2026-01-01T10:00:00Z\tfedora\ta\t\n2026-01-03T10:00:00Z\tfedora\tc\t\n"
	b := "2026-01-01T10:00:00Z\tfedora\ta\t\n2026-01-02T12:00:00+02:00\twindows\tb\tnote\r\n"
	want := "2026-01-01T10:00:00Z\tfedora\ta\t\n2026-01-02T12:00:00+02:00\twindows\tb\tnote\n2026-01-03T10:00:00Z\tfedora\tc\t\n"
	for _, got := range [][]byte{mergeLogs([]byte(a), []byte(b)), mergeLogs([]byte(b), []byte(a)), mergeLogs([]byte(want), []byte(a))} {
		if string(got) != want {
			t.Errorf("merged = %q, want %q", got, want)
		}
	}
	if got := mergeLogs(nil, []byte("\n")); got != nil {
		t.Errorf("empty logs = %q", got)
	}
}

func TestPlanHost(t *testing.T) {
	me := core.HostInfo{OS: "linux", OSPretty: "Fedora", User: "alex", Hostname: "laptop", Home: "/home/alex"}
	second := core.HostInfo{OS: "linux", OSPretty: "Fedora", User: "alex", Hostname: "laptop", Home: "/home/second"}
	other := core.HostInfo{OS: "linux", OSPretty: "Fedora", User: "alex", Hostname: "workstation"}
	at := func(i core.HostInfo, h int) core.HostInfo {
		i.LastSync = time.Date(2026, 1, 1, h, 0, 0, 0, time.UTC)
		return i
	}
	stamps := func(hours ...int) (out []string) {
		for _, h := range hours {
			out = append(out, core.SyncStamp(at(me, h).LastSync))
		}
		return
	}
	m := func(id string, gen int64, i core.HostInfo) Mirror {
		return Mirror{Exists: true, ID: id, Gen: gen, Info: i, HasInfo: true}
	}
	seeded := func(i core.HostInfo) Mirror { return Mirror{Exists: true, Info: i, HasInfo: true} }
	broken := Mirror{Exists: true}
	tests := []struct {
		name        string
		own         bool
		before      bool
		takeOver    bool
		here, there Mirror
		known       HostState
		ids         []string // the mirrors this install wrote
		gen         int64    // the last generation of the first one
		written     []string // the last_sync it wrote
		skip        []string
		want        string // act, then "delete", "union", "skip=…"
	}{
		{name: "own, new on the server", own: true, here: m("a", 1, me), want: "push"},
		{name: "own, server has the rest of a broken push", own: true, here: m("a", 1, me), there: broken, want: "push"},
		{name: "own, equal", own: true, here: m("a", 3, me), there: m("a", 3, me), want: ""},
		{name: "own, changed", own: true, here: m("a", 4, me), there: m("a", 3, me), known: HostState{ID: "a", Gen: 3}, want: "push delete"},
		{name: "own, this folder restored and changed since", own: true, here: m("a", 10, me), there: m("a", 9, me), known: HostState{ID: "a", Gen: 3}, want: "push delete union"},
		{name: "own, server restored from an old backup", own: true, here: m("a", 90, me), there: m("a", 3, me), want: "push delete union"},
		{name: "own, server newer after the mirror run", own: true, here: m("a", 2, me), there: m("a", 3, me), want: ""},
		{name: "own, another home folder has the name", own: true, here: m("b", 1, me), there: m("a", 3, second), want: "refuse"},
		{name: "own, another home folder has the name, before the mirror run", own: true, before: true, there: m("a", 3, second), want: ""},
		{name: "own, other id, same install", own: true, here: m("b", 1, me), there: m("a", 3, me), want: "push union"},
		{name: "own, other id, taken over by a computer that looks the same", own: true, here: m("b", 1, me), there: m("a", 3, me), ids: []string{"b"}, want: "refuse"},
		{name: "own, an earlier id, now described as another computer", own: true, here: m("b", 1, me), there: m("a", 3, other), ids: []string{"b", "a"}, want: "push union"},
		{name: "own, other id, other install", own: true, here: m("b", 1, me), there: m("a", 3, other), want: "refuse"},
		{name: "own, other install, taken over", own: true, takeOver: true, here: m("b", 1, me), there: m("a", 3, other), want: "push union"},
		{name: "own, same id, computer renamed", own: true, here: m("a", 4, me), there: m("a", 3, other), known: HostState{ID: "a", Gen: 3}, want: "push delete"},
		{name: "own, a copy of this computer raised the generation", own: true, here: m("a", 3, at(me, 3)), there: m("a", 4, at(me, 4)), ids: []string{"a"}, gen: 3, written: stamps(1, 3), want: "refuse"},
		{name: "own, a copy of this computer wrote the same generation", own: true, here: m("a", 4, at(me, 5)), there: m("a", 4, at(me, 4)), ids: []string{"a"}, gen: 4, written: stamps(1, 3, 5), want: "refuse"},
		{name: "own, a copy of this computer wrote an earlier generation", own: true, here: m("a", 9, at(me, 7)), there: m("a", 4, at(me, 4)), ids: []string{"a"}, gen: 9, written: stamps(1, 3, 5, 7), want: "refuse"},
		{name: "own, a copy, the name is kept with a new id", own: true, takeOver: true, here: m("b", 9, at(me, 7)), there: m("a", 4, at(me, 4)), ids: []string{"b", "a"}, gen: 9, written: stamps(1, 3, 5, 7), want: "push union"},
		{name: "own, the server has a state of this computer", own: true, here: m("a", 9, at(me, 7)), there: m("a", 4, at(me, 3)), ids: []string{"a"}, gen: 9, written: stamps(1, 3, 5, 7), want: "push delete union"},
		{name: "own, the server has a state from before the first remembered one", own: true, here: m("a", 9, at(me, 7)), there: m("a", 2, at(me, 2)), ids: []string{"a"}, gen: 9, written: stamps(3, 5, 7), want: "push delete union"},
		{name: "before the run: a copy of this computer is newer there", own: true, before: true, here: m("a", 3, at(me, 3)), there: m("a", 4, at(me, 4)), ids: []string{"a"}, gen: 3, written: stamps(1, 3), want: ""},
		{name: "before the run: lost here, a copy of this computer wrote there", own: true, before: true, there: m("a", 4, at(me, 4)), ids: []string{"a"}, gen: 3, written: stamps(1, 3), want: ""},
		{name: "earlier mirror of this copy, the computer with the name goes on", here: m("a", 9, at(me, 5)), there: m("a", 4, at(me, 4)), ids: []string{"b", "a"}, written: stamps(1, 3, 5), want: "fetch delete"},
		{name: "own, no mirror here after the run", own: true, there: m("a", 3, me), want: ""},
		{name: "before the run: lost here", own: true, before: true, there: m("a", 3, me), want: "fetch"},
		{name: "before the run: another computer that looks the same", own: true, before: true, there: m("a", 3, me), ids: []string{"b"}, want: ""},
		{name: "before the run: a broken fetch here", own: true, before: true, here: broken, there: m("a", 3, me), want: "fetch"},
		{name: "before the run: name taken by another install", own: true, before: true, there: m("a", 3, other), want: ""},
		{name: "before the run: local copy restored from a backup", own: true, before: true, here: m("a", 2, me), there: m("a", 9, me), want: "fetch delete"},
		{name: "before the run: normal", own: true, before: true, here: m("a", 3, me), there: m("a", 3, me), want: ""},
		{name: "before the run: new on the server", own: true, before: true, here: m("a", 3, me), want: ""},
		{name: "before the run: other id", own: true, before: true, here: m("b", 1, me), there: m("a", 3, me), want: ""},
		{name: "before the run: no host.json on the server", own: true, before: true, there: Mirror{Exists: true, ID: "a", Gen: 1}, want: ""},

		{name: "other, new here", there: m("a", 3, other), want: "fetch"},
		{name: "other, new here, scratch skipped", there: m("a", 3, other), skip: []string{"scratch"}, want: "fetch skip=scratch"},
		{name: "other, a broken push there", there: broken, want: ""},
		{name: "other, a broken fetch here", here: broken, there: m("a", 3, other), want: "fetch"},
		{name: "other, a broken fetch here and gone there", here: broken, want: ""},
		{name: "other, newer there", here: m("a", 2, other), there: m("a", 3, other), want: "fetch delete"},
		{name: "other, equal", here: m("a", 3, other), there: m("a", 3, other), want: ""},
		{name: "same partition: newer here", here: m("a", 4, other), there: m("a", 3, other), known: HostState{ID: "a", Gen: 3}, want: "push delete"},
		{name: "same partition: new on the server", here: m("a", 4, other), want: "push"},
		{name: "other, removed on the server", here: m("a", 3, other), known: HostState{Fetched: true}, want: "gone"},
		{name: "same partition: removed on the server", here: m("a", 3, other), known: HostState{ID: "a", Gen: 3}, want: "gone"},
		{name: "same partition: a broken push there", here: m("a", 3, other), there: broken, known: HostState{ID: "a", Gen: 3}, want: "push"},
		{name: "earlier mirror of this host, removed on the server", here: m("a", 3, me), known: HostState{ID: "a", Gen: 3}, ids: []string{"b", "a"}, want: "gone"},
		{name: "earlier mirror of this host, removed here", there: m("a", 3, me), known: HostState{ID: "a", Gen: 3}, ids: []string{"b", "a"}, want: "gone"},
		{name: "earlier mirror of this host, the whole folder lost", there: m("a", 3, me), ids: []string{"b", "a"}, want: "fetch"},
		{name: "other, removed here", there: m("a", 3, other), known: HostState{ID: "a", Gen: 3, Fetched: true}, want: "fetch"},
		{name: "other, server went back", here: m("a", 9, other), there: m("a", 3, other), known: HostState{Fetched: true, Skipped: []string{"scratch"}},
			want: "push delete union skip=scratch"},
		{name: "other, skip_on_pull made shorter", here: m("a", 3, other), there: m("a", 3, other),
			known: HostState{Fetched: true, Skipped: []string{"scratch", "state"}}, skip: []string{"scratch"}, want: "fetch delete skip=scratch"},
		{name: "other, new id there, fetched before", here: m("a", 3, other), there: m("b", 1, other), known: HostState{Fetched: true}, want: "fetch"},
		{name: "other, new id here, never sent", here: m("a", 3, other), there: m("b", 1, other), want: "refuse"},
		{name: "own, a stopped take-over, the other computer went on", own: true, here: m("b", 4, at(me, 3)), there: m("a", 5, at(me, 4)), ids: []string{"b", "a"}, gen: 4, written: stamps(1, 3), want: "refuse"},
		{name: "own, a stopped take-over goes on", own: true, here: m("b", 4, at(me, 3)), there: m("a", 4, at(me, 1)), ids: []string{"b", "a"}, gen: 4, written: stamps(1, 3), want: "push union"},
		{name: "other, new id here, the server as it was", here: m("b", 9, me), there: m("a", 3, other), known: HostState{ID: "a", Gen: 3}, want: "push union"},
		{name: "own, a new mirror, the server as it was", own: true, here: m("b", 1, me), there: m("a", 3, me), known: HostState{ID: "a", Gen: 3}, ids: []string{"b", "a"}, want: "push union"},
		{name: "other, taken over on the server by a computer that looks the same", here: m("a", 3, other), there: m("b", 4, other), known: HostState{ID: "a", Gen: 3}, want: "refuse"},
		{name: "earlier mirror of this host", here: m("a", 3, me), there: m("b", 1, other), ids: []string{"c", "a"}, want: "refuse"},
		{name: "two installs with one name", here: m("a", 3, me), there: m("b", 1, other), want: "refuse"},
		{name: "seeded by hand, newer here", here: seeded(at(other, 5)), there: seeded(at(other, 3)), want: "push"},
		{name: "seeded by hand, newer there", here: seeded(at(other, 3)), there: seeded(at(other, 5)), want: "fetch"},
		{name: "seeded by hand, equal", here: seeded(at(other, 3)), there: seeded(at(other, 3)), want: ""},
		{name: "seeded here, a real mirror there", here: seeded(at(other, 5)), there: m("a", 1, at(other, 3)), want: "fetch"},
		{name: "a real mirror here, seeded there", here: m("a", 1, at(other, 3)), there: seeded(at(other, 5)), want: "push union"},
		{name: "ids without generation, newer there", here: m("a", 0, at(other, 3)), there: m("a", 0, at(other, 5)), want: "fetch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PlanHost(HostInput{Host: "fedora", Own: tt.own, Me: me, Here: tt.here, There: tt.there,
				Known: tt.known, Mine: core.OwnMirrors{IDs: tt.ids, Generation: tt.gen, Written: tt.written}, SkipOnPull: tt.skip, BeforeMirror: tt.before, TakeOver: tt.takeOver})
			s := string(got.Act)
			if got.Delete {
				s += " delete"
			}
			if got.Union {
				s += " union"
			}
			if len(got.Skip) > 0 {
				s += " skip=" + strings.Join(got.Skip, ",")
			}
			if s != tt.want {
				t.Errorf("plan = %q, want %q", s, tt.want)
			}
			if (got.Act == HostRefuse || got.Act == HostGone) != (got.Why != "") {
				t.Errorf("act %q has the reason %q", got.Act, got.Why)
			}
		})
	}
}

func TestPlanFiles(t *testing.T) {
	from := Listing{
		".mirror-id": f(9, 9), "host.json": f(9, 9),
		"claude/CLAUDE.md": f(5, 100), "claude/projects/p/a.jsonl": f(50, 100), "claude/projects/p/b.jsonl": f(5, 100),
		"claude/agents/same.md": f(7, 101), "scratch/s/x": f(1, 1),
	}
	to := Listing{
		".mirror-id": f(1, 1), "host.json": f(1, 1),
		"claude/projects/p/a.jsonl": f(40, 50), "claude/projects/p/b.jsonl": f(500, 50), "claude/projects/p/gone.jsonl": f(1, 1),
		"claude/agents/same.md": f(7, 100), "claude/agents/gone.md": f(1, 1), "claude/agents/gone.md.cx-20260101-000000": f(1, 1),
		"claude/history.jsonl": f(1, 1), "claude/file-history/x": f(1, 1), "scratch/s/gone": f(1, 1),
		"state/seen.json": f(1, 1), "claude.json": f(1, 1),
	}
	got := PlanFiles(from, to, true, nil)
	want := FilePlan{
		Copy:   []string{"claude/CLAUDE.md", "claude/projects/p/a.jsonl", "claude/projects/p/b.jsonl", "scratch/s/x"},
		Delete: []string{"claude.json", "claude/agents/gone.md"},
		Aside:  map[string]string{"claude/projects/p/b.jsonl": "claude/projects/p/b.jsonl.cx-19700101-000050"},
		Bytes:  61,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %+v\nwant   %+v", got, want)
	}
	if got := PlanFiles(from, to, false, []string{"scratch"}); len(got.Delete) != 0 || len(got.Copy) != 3 {
		t.Errorf("without delete and scratch: %+v", got)
	}
	if got := PlanFiles(from, to, true, []string{"claude"}); !reflect.DeepEqual(got.Delete, []string{"claude.json"}) {
		t.Errorf("claude skipped: %+v", got)
	}
	if got := PlanFiles(Listing{}, to, true, nil); !reflect.DeepEqual(got.Delete, []string{"claude.json"}) {
		t.Errorf("an empty sender deletes %v", got.Delete)
	}
	if got := PlanUnion(from, to, nil); !reflect.DeepEqual(got, []string{"claude/file-history/x", "claude/history.jsonl", "claude/projects/p/gone.jsonl", "scratch/s/gone"}) {
		t.Errorf("union = %v", got)
	}
}

// A path that is a file on one side and a folder on the other.
func TestPlanFilesOfAnotherType(t *testing.T) {
	folder := Listing{"claude/skills/x/SKILL.md": f(1, 60), "claude/projects/p/x/y/z": f(2, 60)}
	file := Listing{"claude/skills/x": f(3, 90), "claude/projects/p/x": f(4, 90)}
	for _, del := range []bool{true, false} {
		got := PlanFiles(folder, file, del, nil)
		if !reflect.DeepEqual(got.Delete, []string{"claude/skills/x"}) ||
			!reflect.DeepEqual(got.Aside, map[string]string{"claude/projects/p/x": "claude/projects/p/x.cx-19700101-000130"}) {
			t.Errorf("file to folder: %+v", got)
		}
		got = PlanFiles(file, folder, del, nil)
		if !reflect.DeepEqual(got.Delete, []string{"claude/skills/x/SKILL.md"}) ||
			!reflect.DeepEqual(got.Aside, map[string]string{"claude/projects/p/x": "claude/projects/p/x.cx-19700101-000100"}) {
			t.Errorf("folder to file: %+v", got)
		}
	}
	if got := PlanUnion(folder, file, nil); len(got) != 0 {
		t.Errorf("union = %v", got)
	}
}

func TestConflictPathOfALongName(t *testing.T) {
	long := "memory/" + strings.Repeat("ü", 120) + ".md"
	got, other := conflictPath(long, "fedora", 1000), conflictPath(long[:len(long)-4]+"x.md", "fedora", 1000)
	name := got[strings.LastIndex(got, "/")+1:]
	if len(name) > maxName || !utf8.ValidString(name) || !strings.HasSuffix(name, ".fedora.19700101-001640") || got == other {
		t.Errorf("conflictPath = %q (%d bytes)", got, len(name))
	}
}

func TestPlanProgram(t *testing.T) {
	p := func(v string) Program { return Program{Bin: v, Skill: v} }
	tests := []struct {
		here, there Program
		want        ProgramAct
	}{
		{p("1.4.0"), p("1.4.0"), ProgramNone},
		{p("1.10.0"), p("1.9.9"), ProgramPush},
		{p("1.4"), p("1.4.0"), ProgramNone},
		{p("1.4.0"), p("1.4.0.1"), ProgramFetch},
		{p("1.4.0"), Program{}, ProgramPush},
		{Program{}, p("1.4.0"), ProgramFetch},
		{Program{}, Program{}, ProgramNone},
		{p("1.5.0-dev.202601010000"), p("1.4.0"), ProgramFetch},
		{p("1.4.0"), p("dev"), ProgramPush},
		{p("dev-2"), p("dev-1"), ProgramNone},
		{p("dev-2"), Program{}, ProgramPush},
		{Program{Bin: "1.4.0", Skill: "1.5.0"}, p("1.3.0"), ProgramNone}, // a deploy is at work
		{Program{Bin: "1.4.0"}, p("1.3.0"), ProgramPush},                 // no skill at all
	}
	for _, tt := range tests {
		if got := PlanProgram(tt.here, tt.there); got != tt.want {
			t.Errorf("PlanProgram(%v, %v) = %q, want %q", tt.here, tt.there, got, tt.want)
		}
	}
	files := Listing{"bin/VERSION": f(1, 1), "bin/claude-exchange-linux-amd64": f(1, 1), "skill/VERSION": f(1, 1), "skill/claude-exchange/SKILL.md": f(1, 1)}
	put, del := programSteps(files, Listing{"skill/claude-exchange/old.md": f(1, 1), "skill/exchange/SKILL.md": f(1, 1), "bin/other": f(1, 1),
		// The same size and time, but it may be another build.
		"bin/claude-exchange-linux-amd64": f(1, 1)})
	if !reflect.DeepEqual(put, []string{"bin/claude-exchange-linux-amd64", "skill/VERSION", "skill/claude-exchange/SKILL.md", "bin/VERSION"}) ||
		!reflect.DeepEqual(del, []string{"skill/claude-exchange/old.md", "skill/exchange/SKILL.md"}) {
		t.Errorf("steps = %v, %v", put, del)
	}
}

func TestFoldNames(t *testing.T) {
	here := Listing{"memory/Foo.md": f(1, 1), "memory/renamed.md": f(1, 1)}
	there := Listing{"memory/Foo.md": f(1, 1), "memory/foo.md": f(1, 1), "memory/Renamed.md": f(1, 1),
		"memory/B.md": f(1, 1), "memory/b.md": f(1, 1)}
	left := foldNames(here, there, false)
	sort.Strings(left)
	if !reflect.DeepEqual(left, []string{"memory/b.md", "memory/foo.md"}) {
		t.Errorf("left out = %v", left)
	}
	if !reflect.DeepEqual(sortedKeys(there), []string{"memory/B.md", "memory/Foo.md", "memory/Renamed.md"}) {
		t.Errorf("kept = %v", sortedKeys(there))
	}
}

// Two folders whose names differ only in letter case are one on such a file
// system.
func TestFoldNamesOfFolders(t *testing.T) {
	list := func() Listing {
		return Listing{"tools/A/x": f(1, 1), "tools/a/y": f(1, 1), "tools/B/x": f(1, 1), "tools/b/y": f(1, 1), "tools/new/z": f(1, 1)}
	}
	here := Listing{"tools/b/y": f(1, 1), "tools/New/z": f(1, 1)}
	for dirs, want := range map[bool][]string{false: nil, true: {"tools/B/x", "tools/a/y"}} {
		if left := foldNames(here, list(), dirs); !reflect.DeepEqual(left, want) {
			t.Errorf("folders %v: left out = %v", dirs, left)
		}
	}
}

func TestLikeHere(t *testing.T) {
	for range 20 { // maps have no order
		here := Listing{"claude/projects/w/a": f(1, 1), "claude/projects/W/a": f(2, 2), "claude/projects/w/b": f(3, 3), "claude/skills/s": f(4, 4)}
		there := Listing{"claude/projects/w/a": f(1, 1), "claude/projects/W/b": f(3, 3), "claude/skills/S": f(4, 4)}
		likeHere(here, there)
		if got := sortedKeys(there); !reflect.DeepEqual(got, []string{"claude/projects/w/a", "claude/projects/w/b", "claude/skills/S"}) {
			t.Fatalf("there = %v", got)
		}
	}
}

func TestUsable(t *testing.T) {
	for p, want := range map[string][2]bool{ // on Linux, on Windows
		"memory/a b'c é.md":     {true, true},
		"memory/-rf":            {true, true},
		"memory/100%.md":        {true, true},
		"memory/say \"hi\".md":  {true, false},
		"memory/a:b":            {true, false},
		"memory/con.txt":        {true, false},
		"memory/dot.":           {true, false},
		"memory/../../etc/cron": {false, false},
		"/etc/passwd":           {false, false},
		"memory//a":             {false, false},
		"memory/./a":            {false, false},
		"memory/a\\b":           {false, false},
		"memory/a\nb":           {false, false},
		"memory/a\tb":           {false, false},
		"memory/\xff":           {false, false},
		"":                      {false, false},
		"tools/x/.cx-partial/a": {false, false},
		"tools/.a.123.tmp":      {false, false},
	} {
		if got := [2]bool{usable(p, false), usable(p, true)}; got != want {
			t.Errorf("usable(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestBatches(t *testing.T) {
	defer func(n int, b int64) { batchFiles, batchBytes = n, b }(batchFiles, batchBytes)
	batchFiles, batchBytes = 3, 100
	got := batches([]int64{1, 2, 3, 4, 500, 90, 11}, func(n int64) int64 { return n })
	want := [][]int64{{1, 2, 3}, {4}, {500}, {90}, {11}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("batches = %v, want %v", got, want)
	}
}
