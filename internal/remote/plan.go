package remote

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// This file decides what a sync does. Everything in it is a pure function of
// two listings and the saved state: nothing here reads a disk, a clock or the
// network.

// --- shared areas ---

// Act is what happens to one shared file.
type Act string

const (
	ActPush        Act = "push"        // this side's version goes to the server
	ActFetch       Act = "fetch"       // the server's version comes here
	ActTrashHere   Act = "trash here"  // deleted on the server
	ActTrashThere  Act = "trash there" // deleted here
	ActTouch       Act = "touch"       // same content: take over the server's time
	ActKeepHere    Act = "keep here"   // conflict, this side's version wins
	ActKeepThere   Act = "keep there"  // conflict, the server's version wins
	ActMerge       Act = "merge"       // an inbox log: both sets of lines
	serverName         = "server"      // the author of a conflict copy that came from there
	conflictLayout     = "20060102-150405"
)

// Change is one planned step. Here and There are the versions the plan was
// made from; the step is left out when the file is another one by then.
type Change struct {
	Path        string
	Act         Act
	Here, There *File
	// Copy is where the losing version of a conflict goes, on both sides.
	Copy string
}

// bytes is what the change transfers.
func (c Change) bytes() int64 {
	var n int64
	switch c.Act {
	case ActPush:
		n = c.Here.Size
	case ActFetch:
		n = c.There.Size
	case ActKeepHere, ActKeepThere, ActMerge:
		n = c.Here.Size + c.There.Size
	}
	return n
}

// SharedInput is what PlanShared decides from.
type SharedInput struct {
	Host        string // the name in a conflict copy of this side's version
	Here, There Listing
	// NoHere and NoThere name the areas whose folder is missing on a side.
	// That is a loss, not a deletion of every file in it.
	NoHere, NoThere map[string]bool
	// Base is the state after the last sync, nil when there is none or when
	// the server went back in time since.
	Base Listing
	// Same says for a path with the same size on both sides whether the
	// content is the same too. A path that is missing here gets into
	// SharedPlan.Check.
	Same map[string]bool
}

// SharedPlan is the result of PlanShared.
type SharedPlan struct {
	Changes []Change
	// Base is the new state when nothing of Changes is done: files that are
	// equal on both sides, and the old entries of files that are not.
	Base Listing
	// Check are the paths whose content must be compared first. Their
	// change is planned as if the content differs.
	Check []string
	// Clash are paths that are a file on one side and a folder on the
	// other. They are left alone.
	Clash []string
}

// PlanShared compares the shared areas file by file with the last state.
func PlanShared(in SharedInput) SharedPlan {
	plan := SharedPlan{Base: Listing{}}
	paths := map[string]bool{}
	for p := range in.Here {
		paths[p] = true
	}
	for p := range in.There {
		paths[p] = true
	}
	hereDirs, thereDirs := dirsOf(in.Here), dirsOf(in.There)
	for _, p := range sortedKeys(paths) {
		h, onHere := in.Here[p]
		t, onThere := in.There[p]
		b, known := in.Base[p]
		// Removing the whole folder .conflicts is a way to say "done with
		// them"; any other missing area folder is a loss.
		if a := areaOf(p); a != conflictDir && (in.NoHere[a] || in.NoThere[a]) {
			known = false
		}
		var hp, tp *File
		if onHere {
			hp = &h
		}
		if onThere {
			tp = &t
		}
		c := Change{Path: p, Here: hp, There: tp}
		add := func(a Act) {
			c.Act = a
			plan.Changes = append(plan.Changes, c)
			if known {
				plan.Base[p] = b
			}
		}
		switch {
		case onHere && onThere:
			hereNew, thereNew := !known || !same(h, b), !known || !same(t, b)
			switch {
			case same(h, t):
				plan.Base[p] = h
			case !hereNew && !thereNew:
				// Both within the slack of the old time, not of each other.
				plan.Base[p] = b
			case !thereNew:
				add(ActPush)
			case !hereNew:
				add(ActFetch)
			default:
				if h.Size == t.Size {
					eq, checked := in.Same[p]
					if eq {
						add(ActTouch)
						continue
					}
					if !checked {
						plan.Check = append(plan.Check, p)
					}
				}
				if isInboxLog(p) {
					add(ActMerge)
				} else if h.Mtime > t.Mtime {
					c.Copy = conflictPath(p, serverName, t.Mtime)
					add(ActKeepHere)
				} else {
					c.Copy = conflictPath(p, in.Host, h.Mtime)
					add(ActKeepThere)
				}
			}
		case onHere:
			switch {
			case known && same(h, b):
				add(ActTrashHere)
			case clashes(p, in.There, thereDirs):
				plan.Clash = append(plan.Clash, p)
				if known {
					plan.Base[p] = b
				}
			default:
				add(ActPush)
			}
		case onThere:
			switch {
			case known && same(t, b):
				add(ActTrashThere)
			case clashes(p, in.Here, hereDirs):
				plan.Clash = append(plan.Clash, p)
				if known {
					plan.Base[p] = b
				}
			default:
				add(ActFetch)
			}
		}
	}
	return plan
}

// clashes reports whether p cannot be created next to the files in l: p is a
// folder there, or one of its folders is a file there.
func clashes(p string, l Listing, dirs map[string]bool) bool {
	if dirs[p] {
		return true
	}
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		if _, ok := l[d]; ok {
			return true
		}
	}
	return false
}

// dirsOf are the folders that the files in l need.
func dirsOf(l Listing) map[string]bool {
	out := map[string]bool{}
	for p := range l {
		for d := path.Dir(p); d != "." && !out[d]; d = path.Dir(d) {
			out[d] = true
		}
	}
	return out
}

// isInboxLog reports whether p is inbox/<host>/.log, to which every sender
// adds lines.
func isInboxLog(p string) bool {
	parts := strings.Split(p, "/")
	return len(parts) == 3 && parts[0] == "inbox" && parts[2] == ".log"
}

// conflictPath is the place for the losing version of p. It is named after
// that version, so a sync that is repeated after a break writes the same copy
// and not a second one.
func conflictPath(p, host string, mtime int64) string {
	p = strings.TrimPrefix(p, conflictDir+"/")
	return conflictDir + "/" + p + "." + host + "." + time.Unix(mtime, 0).UTC().Format(conflictLayout)
}

// mergeLogs joins two versions of an inbox log: every line once, sorted by
// its time, which is the first field.
func mergeLogs(a, b []byte) []byte {
	seen := map[string]bool{}
	var lines []string
	for _, l := range strings.Split(string(a)+"\n"+string(b), "\n") {
		if l = strings.TrimRight(l, "\r"); l == "" || seen[l] {
			continue
		}
		seen[l] = true
		lines = append(lines, l)
	}
	when := func(l string) time.Time {
		s, _, _ := strings.Cut(l, "\t")
		t, _ := time.Parse(time.RFC3339, s)
		return t
	}
	sort.SliceStable(lines, func(i, j int) bool {
		ti, tj := when(lines[i]), when(lines[j])
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return lines[i] < lines[j]
	})
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// --- host mirrors ---

// Mirror is one side's hosts/<host>/ without its files.
type Mirror struct {
	Exists  bool
	ID      string // of .mirror-id, "" without one
	Gen     int64
	Info    core.HostInfo
	HasInfo bool // host.json is there and readable
}

// complete reports whether the mirror ever arrived as a whole: host.json and
// .mirror-id come last.
func (m Mirror) complete() bool { return m.Exists && (m.ID != "" || m.HasInfo) }

// HostState is what the state file keeps about a host.
type HostState struct {
	// Fetched is true when the mirror came from the server.
	Fetched bool `json:"fetched,omitempty"`
	// ID and Gen are what the server had after the last sync.
	ID  string `json:"id,omitempty"`
	Gen int64  `json:"gen,omitempty"`
	// Skipped are the folders that were not fetched (skip_on_pull).
	Skipped []string `json:"skipped,omitempty"`
}

// HostAct is what happens to one host mirror.
type HostAct string

const (
	HostNone   HostAct = ""
	HostPush   HostAct = "push"
	HostFetch  HostAct = "fetch"
	HostRefuse HostAct = "refuse" // the server's folder belongs to another install
	HostGone   HostAct = "gone"   // it came from the server and is gone there now
)

// HostInput is what PlanHost decides from.
type HostInput struct {
	Host        string
	Own         bool // it is this install's own mirror
	Me          core.HostInfo
	Here, There Mirror
	Known       HostState
	SkipOnPull  []string
	// BeforeMirror asks only whether the own mirror must come back from the
	// server before the mirror run writes into it.
	BeforeMirror bool
	// TakeOver pushes the own mirror over another install's (cx install
	// --host given by the user).
	TakeOver bool
}

// HostPlan is the result of PlanHost.
type HostPlan struct {
	Host string
	Act  HostAct
	// Delete removes files on the receiving side that the sender does not
	// have. PlanFiles limits it further.
	Delete bool
	// Union first fetches archived files that only the server has.
	Union bool
	// Skip are the first-level folders left out of the comparison.
	Skip []string
	Why  string // for HostRefuse and HostGone
}

// PlanHost decides which side of a host mirror is newer. A mirror has one
// writer, so it goes as a whole.
func PlanHost(in HostInput) HostPlan {
	h, t := in.Here, in.There
	plan := HostPlan{Host: in.Host}
	push := func(del bool) HostPlan {
		plan.Act, plan.Delete = HostPush, del
		if !in.Own {
			plan.Skip = in.Known.Skipped
		}
		return plan
	}
	fetch := func(del bool) HostPlan {
		plan.Act, plan.Delete = HostFetch, del && !in.Own
		if !in.Own {
			plan.Skip = in.SkipOnPull
		}
		return plan
	}
	refuse := func(reason string) HostPlan {
		plan.Act, plan.Why = HostRefuse, reason
		return plan
	}

	if in.Own {
		mine, reason := true, ""
		if t.HasInfo {
			mine, reason = core.SameInstall(t.Info, in.Me)
		}
		if in.BeforeMirror {
			lost := !h.complete() && t.complete() && t.HasInfo && mine
			behind := h.ID != "" && h.ID == t.ID && t.Gen > h.Gen
			if lost || behind {
				return fetch(false)
			}
			return plan
		}
		switch {
		case !h.complete():
			return plan // no mirror run yet
		case !t.complete():
			return push(false)
		case h.ID != "" && h.ID == t.ID:
			if h.Gen > t.Gen || (h.Gen == 0 && t.Gen == 0 && later(h, t)) {
				return push(h.Gen > t.Gen)
			}
			return plan
		case mine:
			plan.Union = true
			return push(false)
		case in.TakeOver:
			return push(false)
		}
		return refuse(fmt.Sprintf("the server's folder hosts/%s belongs to another install, %s (%s), so this host must not mirror into it; "+
			"give this host its own name with cx install --host NAME, or take the name over with cx install --host %s",
			in.Host, t.Info.Describe(), reason, in.Host))
	}

	switch {
	case !h.complete() && !t.complete():
		return plan
	case !h.complete():
		return fetch(false)
	case !t.complete():
		if in.Known.Fetched {
			plan.Act = HostGone
			plan.Why = fmt.Sprintf("the host %s was removed on the server; its copy stays here", in.Host)
			return plan
		}
		return push(false)
	case h.ID != "" && h.ID == t.ID:
		switch {
		case h.Gen > t.Gen:
			return push(true)
		case t.Gen > h.Gen:
			return fetch(true)
		case h.Gen == 0 && later(h, t):
			return push(false)
		case h.Gen == 0 && later(t, h):
			return fetch(false)
		case slices.ContainsFunc(in.Known.Skipped, func(d string) bool { return !slices.Contains(in.SkipOnPull, d) }):
			// skip_on_pull was made shorter: get what is missing.
			return fetch(true)
		}
		return plan
	case h.ID == "" && t.ID == "":
		// Seeded by hand.
		switch {
		case later(h, t):
			return push(false)
		case later(t, h):
			return fetch(false)
		}
		return plan
	}
	// Two different mirrors under one name.
	if in.Known.Fetched || h.ID == "" {
		return fetch(false)
	}
	if h.HasInfo && t.HasInfo {
		if ok, _ := core.SameInstall(t.Info, h.Info); !ok {
			return refuse(fmt.Sprintf("two installs use the host name %s: here %s, on the server %s; neither copy is changed; "+
				"give one of them another name with cx install --host NAME", in.Host, h.Info.Describe(), t.Info.Describe()))
		}
	}
	return push(false)
}

// later reports whether a was synced after b, by host.json.
func later(a, b Mirror) bool {
	return a.Info.LastSync.Sub(b.Info.LastSync) > mtimeSlack*time.Second
}

// FilePlan is what moves between two copies of a host mirror. Paths are
// relative to hosts/<host>/.
type FilePlan struct {
	Copy   []string
	Delete []string
	// Aside renames a larger archived file on the receiving side before a
	// smaller one replaces it.
	Aside map[string]string
	Bytes int64 // of Copy
}

func (p FilePlan) empty() bool { return len(p.Copy)+len(p.Delete)+len(p.Aside) == 0 }

// lastFiles are sent by themselves at the end: they make the mirror complete.
var lastFiles = map[string]bool{".mirror-id": true, "host.json": true}

// PlanFiles compares the files of a host mirror. from is the newer side. With
// del, files that only the receiving side has are deleted, except in the
// archive zones, copies set aside, and below a first-level folder that the
// sender does not have at all.
func PlanFiles(from, to Listing, del bool, skip []string) FilePlan {
	plan := FilePlan{Aside: map[string]string{}}
	tops := map[string]bool{}
	for p := range from {
		tops[areaOf(p)] = true
	}
	for _, p := range sortedKeys(from) {
		if lastFiles[p] || slices.Contains(skip, areaOf(p)) {
			continue
		}
		f := from[p]
		old, exists := to[p]
		if exists && same(f, old) {
			continue
		}
		plan.Copy = append(plan.Copy, p)
		plan.Bytes += f.Size
		if exists && archive(p) && old.Size > f.Size {
			aside := asideName(p, old.Mtime)
			if _, taken := to[aside]; !taken {
				plan.Aside[p] = aside
			}
		}
	}
	if !del {
		return plan
	}
	for _, p := range sortedKeys(to) {
		_, exists := from[p]
		if exists || lastFiles[p] || archive(p) || keptCopy(p) || slices.Contains(skip, areaOf(p)) {
			continue
		}
		if strings.Contains(p, "/") && !tops[areaOf(p)] {
			continue
		}
		plan.Delete = append(plan.Delete, p)
	}
	return plan
}

// asideName is the name the mirror uses for a copy it keeps (DESIGN §3).
func asideName(p string, mtime int64) string {
	return p + ".cx-" + time.Unix(mtime, 0).UTC().Format("20060102-150405")
}

// PlanUnion lists the archived files that only the server has.
func PlanUnion(here, there Listing) []string {
	var out []string
	for _, p := range sortedKeys(there) {
		if _, ok := here[p]; !ok && archive(p) {
			out = append(out, p)
		}
	}
	return out
}

// --- program and skill ---

// ProgramAct says which way the program and the skill go.
type ProgramAct string

const (
	ProgramNone  ProgramAct = ""
	ProgramPush  ProgramAct = "push"
	ProgramFetch ProgramAct = "fetch"
)

// Program is the content of bin/VERSION and skill/VERSION on one side.
type Program struct{ Bin, Skill string }

// ready reports whether a deploy is finished: bin/VERSION comes last and
// says the same as skill/VERSION then.
func (p Program) ready() bool { return p.Bin != "" && (p.Skill == p.Bin || p.Skill == "") }

// PlanProgram compares the two versions; the higher one wins. A development
// build, whose version is not a dotted number, only fills an empty place.
func PlanProgram(here, there Program) ProgramAct {
	newer := func(a, b Program) bool {
		if !a.ready() {
			return false
		}
		if b.Bin == "" {
			return true
		}
		va, oka := dotted(a.Bin)
		vb, okb := dotted(b.Bin)
		switch {
		case !oka:
			return false
		case !okb:
			return true
		}
		return slices.Compare(va, vb) > 0
	}
	switch {
	case newer(here, there):
		return ProgramPush
	case newer(there, here):
		return ProgramFetch
	}
	return ProgramNone
}

// dotted splits a version such as 1.4.0 into its numbers, without zeros at
// the end.
func dotted(v string) ([]int, bool) {
	var out []int
	for _, part := range strings.Split(v, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || part[0] == '+' || part[0] == '-' {
			return nil, false
		}
		out = append(out, n)
	}
	for len(out) > 0 && out[len(out)-1] == 0 {
		out = out[:len(out)-1]
	}
	return out, true
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
