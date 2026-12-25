//go:build !windows

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// The random models. A world is a server and several computers whose users,
// and accidents, do things in random order: edits, deletions, renames, syncs,
// lines that break, killed syncs, backups that are restored, lost folders. Then
// every computer syncs until nothing moves, and nothing may be lost, come back
// or differ. The model of the shared areas is here, the one of the host
// mirrors in mirrormodel_test.go.
//
// A normal test run plays one small world of each. To search:
//
//	CLAUDE_EXCHANGE_MODEL_SECS=600 CLAUDE_EXCHANGE_MODEL_SEED=1000 go test ./internal/remote -run Model -v -timeout 0
//
// A world that fails prints its seed and its story. Kills depend on the time,
// so a seed does not always give the same world.

// mrun is a fast stand-in for ssh, scp and rsync.
type mrun struct {
	root, dir string
	rsync     bool
	n         int
	hook      func(n int, after bool) error
}

func (s *mrun) Has(name string) bool { return name != "rsync" || s.rsync }
func (s *mrun) Run(ctx context.Context, c Command) (Output, error) {
	s.n++
	n := s.n
	lost := Output{Code: 255, Stderr: "ssh: connect to host nas port 22: Connection timed out"}
	if s.hook != nil {
		if s.hook(n, false) != nil {
			return lost, nil
		}
	}
	if ctx.Err() != nil {
		return Output{}, context.Cause(ctx)
	}
	i := slices.Index(c.Args, "--")
	args := slices.Clone(c.Args[i+1:])
	for k, a := range args {
		args[k] = strings.TrimPrefix(a, "nas:")
	}
	var cmd *exec.Cmd
	switch c.Name {
	case "ssh":
		cmd = exec.Command(args[1], args[2:]...)
		pre := "sync() { :; }\n"
		if !s.rsync {
			pre += "command() { case $2 in rsync) return 1;; *) return 0;; esac; }\n"
		}
		c.Stdin = append([]byte(pre), c.Stdin...)
	case "scp":
		cmd = exec.Command("cp", "-r", "-p", "--", args[0], args[1])
	case "rsync":
		opts := slices.Clone(c.Args[:i])
		if k := slices.Index(opts, "-e"); k >= 0 {
			opts = slices.Delete(opts, k, k+2)
		}
		cmd = exec.Command("rsync", append(append(opts, "--"), args...)...)
	}
	cmd.Stdin, cmd.Dir = bytes.NewReader(c.Stdin), s.dir
	var out, msg bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &msg
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return Output{}, err
	}
	if s.hook != nil {
		if s.hook(n, true) != nil {
			return lost, nil
		}
	}
	return Output{Stdout: out.Bytes(), Stderr: msg.String(), Code: cmd.ProcessState.ExitCode()}, nil
}

func menv(root, base, host, share string) *core.Env {
	home := filepath.Join(base, "home-"+host)
	target, err := core.ParseTarget("nas:" + root)
	if err != nil {
		panic(err)
	}
	return &core.Env{Host: host, OS: "linux", Home: home, Isolated: true,
		ConfigDir: home + "/config", StateDir: home + "/state", ClaudeDir: home + "/.claude", ClaudeJSON: home + "/.claude.json",
		ShareRoot: share, Remote: core.Remote{Target: target, Method: core.MethodAuto}}
}

// TestModelChild is one sync in a process of its own, to be killed.
func TestModelChild(t *testing.T) {
	v := os.Getenv("CLAUDE_EXCHANGE_MODEL_CHILD")
	if v == "" {
		t.Skip("started by TestModel")
	}
	f := strings.Split(v, "|") // root base host share rsync batch
	batchFiles, _ = strconv.Atoi(f[5])
	Sync(context.Background(), menv(f[0], f[1], f[2], f[3]), Options{Runner: &mrun{root: f[0], dir: f[1], rsync: f[4] == "true"}})
}

// mcomp is a computer: a folder and the hosts that use it.
type mcomp struct {
	name, base, share string
	hosts             []string
	rsync             bool
	fat               bool  // its file system keeps every second second only
	off               int64 // its clock minus the time
	snap              string
	run               *mrun
}

// world is what the model knows. Every version of a file has its own word, so
// st can say of each what must have become of it.
type world struct {
	t       *testing.T
	r       *rand.Rand
	dir     string
	root    string
	comps   []*mcomp
	now     int64
	used    map[int64]bool
	next    int
	st      map[string]string // path|word -> must exist, dead (deleted), may exist
	free    map[string]bool   // content that the user threw away
	taint   map[string]bool   // content that was around when a sync broke
	ssnap   string
	log     []string
	fileDir bool // paths that are a file once and a folder later
	loss    bool // folders of shared areas get lost
	bad     int
	loose   bool // a server or a state went back: deletions made before the next sync do not count
}

func (w *world) say(f string, a ...any) { w.log = append(w.log, fmt.Sprintf(f, a...)) }

// files reads the first word of every file below the areas.
func files(root string, areas ...string) map[string]string {
	out := map[string]string{}
	for _, a := range areas {
		filepath.WalkDir(filepath.Join(root, a), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			if generated[rel] || neverSent(d.Name()) {
				return nil
			}
			b, _ := os.ReadFile(p)
			s, _, _ := strings.Cut(string(b), " ")
			out[rel] = s
			return nil
		})
	}
	return out
}

var liveAreas = []string{"memory", "tools", "handoffs", "inbox"}

func live(root string) map[string]string { return files(root, liveAreas...) }

func (w *world) paths() []string {
	p := []string{"memory/a.md", "memory/b.md", "memory/A.md", "handoffs/h.md", "tools/t/run", "tools/t/tool.json", "inbox/c0/big"}
	if w.fileDir {
		p = append(p, "tools/d", "tools/d/x", "tools/d/x/y", "inbox/c0/big/1", "inbox/c0/big/2")
	}
	return p
}

func (w *world) dead(c *mcomp, rel string) {
	full := filepath.Join(c.share, rel)
	if st, err := os.Lstat(full); err != nil {
		return
	} else if st.IsDir() {
		for p, x := range files(c.share, rel) {
			w.st[p+"|"+x] = "dead"
		}
	} else {
		b, _ := os.ReadFile(full)
		x, _, _ := strings.Cut(string(b), " ")
		w.st[rel+"|"+x] = "dead"
	}
	os.RemoveAll(full)
}

func (w *world) clear(c *mcomp, rel string) { // makes room for a file at rel
	for d := filepath.Dir(rel); strings.Contains(d, "/"); d = filepath.Dir(d) {
		if st, err := os.Lstat(filepath.Join(c.share, d)); err == nil && !st.IsDir() {
			w.dead(c, d)
		}
	}
	w.dead(c, rel)
}

func (w *world) prune(c *mcomp, rel string) {
	for d := filepath.Dir(rel); strings.Contains(d, "/"); d = filepath.Dir(d) {
		if os.Remove(filepath.Join(c.share, d)) != nil {
			return
		}
	}
}

func (w *world) stamp(c *mcomp, full string) {
	w.now += 7 + w.r.Int63n(3600)
	m := w.now + c.off
	for busy := true; busy; {
		busy = false
		for k := m - 6; k <= m+6; k++ {
			if w.used[k] {
				busy = true
			}
		}
		if busy {
			m += 7
		}
	}
	w.used[m] = true
	if c.fat {
		m &^= 1
	}
	os.Chtimes(full, time.Unix(m, 0), time.Unix(m, 0))
}

func (w *world) edit(c *mcomp) {
	ps := w.paths()
	p := ps[w.r.Intn(len(ps))]
	full := filepath.Join(c.share, p)
	switch k := w.r.Intn(10); {
	case k < 6:
		w.clear(c, p)
		w.next++
		x := fmt.Sprintf("v%d", w.next)
		os.MkdirAll(filepath.Dir(full), 0o755)
		size := []int{20, 20, 25, 3000, 200000}[w.r.Intn(5)]
		os.WriteFile(full, []byte(x+" "+strings.Repeat("x", size-len(x))), 0o644)
		w.stamp(c, full)
		w.st[p+"|"+x] = "must"
		w.say("%s writes %s = %s", c.name, p, x)
	case k < 8:
		if core.Exists(full) {
			w.say("%s deletes %s", c.name, p)
			w.dead(c, p)
			w.prune(c, p)
		}
	default:
		q := ps[w.r.Intn(len(ps))]
		st, err := os.Lstat(full)
		if err != nil || st.IsDir() || p == q || strings.HasPrefix(q, p+"/") {
			return
		}
		b, _ := os.ReadFile(full)
		x, _, _ := strings.Cut(string(b), " ")
		tmp := filepath.Join(c.share, ".cx-hold")
		os.Rename(full, tmp)
		w.st[p+"|"+x] = "dead"
		w.prune(c, p)
		w.clear(c, q)
		to := filepath.Join(c.share, q)
		os.MkdirAll(filepath.Dir(to), 0o755)
		if err := os.Rename(tmp, to); err != nil {
			w.t.Fatal(err)
		}
		if w.st[q+"|"+x] != "" {
			w.st[q+"|"+x] = "may"
			w.free[x] = true
		} else {
			w.st[q+"|"+x] = "must"
		}
		w.say("%s renames %s to %s (%s)", c.name, p, q, x)
	}
}

func (w *world) fatten(c *mcomp) {
	if !c.fat {
		return
	}
	filepath.WalkDir(c.share, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && !strings.Contains(p, "/.remote/") {
			if i, err := d.Info(); err == nil && (i.ModTime().Unix()&1 == 1 || i.ModTime().Nanosecond() != 0) {
				m := time.Unix(i.ModTime().Unix()&^1, 0)
				os.Chtimes(p, m, m)
			}
		}
		return nil
	})
}

func (w *world) sync(c *mcomp, hook func(int, bool) error) Result {
	h := c.hosts[w.r.Intn(len(c.hosts))]
	c.run.hook, c.run.n = hook, 0
	res, err := Sync(context.Background(), menv(w.root, c.base, h, c.share), Options{Runner: c.run})
	c.run.hook = nil
	if err != nil {
		w.say("%s sync error %v", c.name, err)
	}
	w.fatten(c)
	w.say("%s syncs: sent %d fetched %d removed %d late %v conflicts %v busy %v err %v notes %v", c.name, res.Sent, res.Fetched, res.Removed, res.Late, res.Conflicts, res.Busy, res.Err, res.Notes)
	return res
}

// agelocks lets the time pass after which a lock counts as left behind.
func (w *world) agelocks(c *mcomp) {
	o := time.Now().Add(-time.Hour)
	for _, g := range []string{w.root + "/.cx-lock*", w.root + "/.cx-lock*/owner", c.share + "/.locks/*", c.share + "/.locks/.*.break", c.base + "/home-*/state/*.lock"} {
		l, _ := filepath.Glob(g)
		for _, p := range l {
			os.Chtimes(p, o, o)
		}
	}
}

func (w *world) taintAll(c *mcomp) {
	for _, d := range []string{c.share, w.root} {
		for p, x := range live(d) {
			w.taint[p+"|"+x] = true
		}
	}
}

// drop forgets what exists nowhere after a loss.
func (w *world) drop() {
	have := map[string]bool{}
	for _, d := range append([]string{w.root}, func() (l []string) {
		for _, c := range w.comps {
			l = append(l, c.share)
		}
		return
	}()...) {
		for p, x := range live(d) {
			have[p+"|"+x] = true
			if w.st[p+"|"+x] == "dead" {
				w.st[p+"|"+x] = "may"
			}
		}
		for _, x := range files(d, ".conflicts") {
			have[x] = true
		}
	}
	for k, s := range w.st {
		_, x, _ := strings.Cut(k, "|")
		if s == "must" && !have[x] && !have[k] {
			w.st[k] = "may"
			w.say("  (%s is lost with it)", k)
		}
	}
}

func (w *world) everywhere() map[string]bool {
	have := map[string]bool{}
	for _, d := range append([]string{w.root}, func() (l []string) {
		for _, c := range w.comps {
			l = append(l, c.share)
		}
		return
	}()...) {
		for _, x := range files(d, append(liveAreas, ".conflicts")...) {
			have[x] = true
		}
	}
	return have
}

func cp(t *testing.T, from, to string) {
	os.RemoveAll(to)
	if out, err := exec.Command("cp", "-a", from, to).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
}

func (w *world) step() {
	r := w.r
	c := w.comps[r.Intn(len(w.comps))]
	switch k := r.Intn(104); {
	case k < 45:
		w.edit(c)
	case k < 68:
		w.sync(c, nil)
	case k < 74: // the line breaks
		n, after := 1+r.Intn(9), r.Intn(2) == 0
		w.taintAll(c)
		w.say("%s: the line breaks at %d after %v", c.name, n, after)
		w.sync(c, func(i int, a bool) error {
			if i > n || (i == n && a == after) {
				return os.ErrClosed
			}
			return nil
		})
		w.taintAll(c)
		w.agelocks(c)
	case k < 81: // kill -9
		w.taintAll(c)
		cmd := exec.Command(os.Args[0], "-test.run=^TestModelChild$")
		cmd.Env = append(os.Environ(), "CLAUDE_EXCHANGE_MODEL_CHILD="+strings.Join([]string{w.root, c.base, c.hosts[0], c.share, fmt.Sprint(c.rsync), fmt.Sprint(batchFiles)}, "|"))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Start()
		pg := cmd.Process.Pid
		ms := r.Intn(220)
		time.Sleep(time.Duration(ms) * time.Millisecond)
		cmd.Process.Kill()
		cmd.Wait()
		for syscall.Kill(-pg, 0) == nil { // what it started ends
			time.Sleep(5 * time.Millisecond)
		}
		w.fatten(c)
		w.taintAll(c)
		w.agelocks(c)
		w.say("%s: sync killed after %d ms", c.name, ms)
	case k < 87: // an edit while the sync runs
		n := 1 + r.Intn(9)
		w.say("%s: edits during the next sync, at %d", c.name, n)
		w.sync(c, func(i int, a bool) error {
			if i == n && a {
				w.edit(c)
			}
			return nil
		})
	case k < 88: // two at the same moment
		d := w.comps[r.Intn(len(w.comps))]
		if c == d {
			return
		}
		w.say("%s and %s sync at the same moment", c.name, d.name)
		done := make(chan Result)
		for _, x := range []*mcomp{c, d} {
			go func() {
				res, _ := Sync(context.Background(), menv(w.root, x.base, x.hosts[0], x.share), Options{Runner: x.run})
				done <- res
			}()
		}
		for range 2 {
			q := <-done
			w.say("  sent %d fetched %d removed %d late %v conflicts %v err %v notes %v", q.Sent, q.Fetched, q.Removed, q.Late, q.Conflicts, q.Err, q.Notes)
		}
		w.fatten(c)
		w.fatten(d)
	case k < 91: // settle conflicts
		l := files(c.share, ".conflicts")
		for _, p := range sortedKeys(l) {
			if r.Intn(2) == 0 {
				w.free[l[p]] = true
				os.Remove(filepath.Join(c.share, p))
				w.say("%s settles %s (%s)", c.name, p, l[p])
			}
		}
	case k < 92:
		c.snap = filepath.Join(w.dir, "snap-"+c.name)
		cp(w.t, c.share, c.snap)
		w.say("%s: backup of the folder", c.name)
	case k < 94:
		if c.snap != "" {
			cp(w.t, c.snap, c.share)
			w.say("%s: folder restored", c.name)
			w.agelocks(c)
			var s state
			l, _ := filepath.Glob(c.share + "/.remote/*.json")
			if len(l) == 1 {
				b, _ := os.ReadFile(l[0])
				json.Unmarshal(b, &s)
			}
			for p, x := range live(c.share) {
				b, ok := s.Files[p]
				f, _ := statFile(filepath.Join(c.share, p))
				if !ok || !same(f, untriple(b)) {
					if w.st[p+"|"+x] == "dead" {
						w.st[p+"|"+x] = "may"
					}
				}
			}
			w.drop()
		}
	case k < 96:
		w.ssnap = filepath.Join(w.dir, "snap-server")
		cp(w.t, w.root, w.ssnap)
		w.say("backup of the server")
	case k < 98:
		if w.ssnap != "" {
			cp(w.t, w.ssnap, w.root)
			w.say("server restored")
			w.loose = true
			for k, s := range w.st {
				if s == "dead" {
					w.st[k] = "may"
				}
			}
			w.drop()
		}
	case k < 102: // one area is put back from the backup
		a, d, snap := liveAreas[r.Intn(2)], c.share, c.snap
		if r.Intn(2) == 0 {
			d, snap = w.root, w.ssnap
		}
		if !w.loss || snap == "" || !core.Exists(filepath.Join(snap, a)) {
			return
		}
		cp(w.t, filepath.Join(snap, a), filepath.Join(d, a))
		w.say("folder %s of %s restored", a, d)
		w.loose = true
		w.drop()
	default:
		if w.loss {
			a := liveAreas[r.Intn(2)]
			d := c.share
			if r.Intn(2) == 0 {
				d = w.root
			}
			os.RemoveAll(filepath.Join(d, a))
			w.say("folder %s of %s is lost", a, d)
			w.drop()
			if d != w.root {
				w.sync(c, nil)
			}
		} else { // state lost
			os.RemoveAll(filepath.Join(c.share, ".remote"))
			w.say("%s: state file lost", c.name)
			w.loose = true
			for k, s := range w.st {
				if s == "dead" {
					w.st[k] = "may"
				}
			}
		}
	}
}

func (w *world) check() {
	clash, stuck := false, false
	for round := 0; ; round++ {
		quiet := true
		clash, stuck = false, false
		for _, c := range w.comps {
			w.agelocks(c)
			res := w.sync(c, nil)
			if res.Sent+res.Fetched+res.Removed > 0 || len(res.Late) > 0 || res.Err != nil || res.Busy {
				quiet = false
			}
			for _, n := range res.Notes {
				clash = clash || strings.Contains(n, "file on one side")
			}
			stuck = stuck || len(res.Late) > 0 || res.Err != nil
		}
		if quiet {
			break
		}
		if round > 8 {
			w.fail("never quiet (late or errors: %v)", stuck)
			break
		}
	}
	srv := live(w.root)
	all := files(w.root, append(liveAreas, ".conflicts")...)
	if !clash {
		for _, c := range w.comps {
			mine := files(c.share, append(liveAreas, ".conflicts")...)
			for p, x := range all {
				if mine[p] != x {
					w.fail("%s has %q at %s, the server %s", c.name, mine[p], p, x)
				}
			}
			for p, x := range mine {
				if all[p] == "" {
					w.fail("%s has %s at %s, the server nothing", c.name, x, p)
				}
			}
		}
	}
	have := map[string]bool{}
	for _, x := range all {
		have[x] = true
	}
	if clash {
		have = w.everywhere()
	}
	for _, k := range sortedKeys(w.st) {
		p, x, _ := strings.Cut(k, "|")
		switch s := w.st[k]; {
		case s == "must" && !have[x] && !w.free[x]:
			w.fail("LOST %s", k)
		case s == "dead" && srv[p] == x && !w.taint[k] && !w.loose:
			w.fail("BACK %s", k)
		case s == "dead" && srv[p] == x:
			w.say("back after a broken sync: %s", k)
			w.st[k] = "may"
		}
	}
	w.loose = false
}

func (w *world) fail(f string, a ...any) {
	w.bad++
	w.say("FAIL "+f, a...)
}

// newWorld makes a world with its server.
func newWorld(t *testing.T, seed int64) *world {
	r := rand.New(rand.NewSource(seed))
	dir := filepath.Join(t.TempDir(), fmt.Sprint(seed))
	w := &world{t: t, r: r, dir: dir, root: dir + "/server", now: epoch.Unix(), used: map[int64]bool{},
		st: map[string]string{}, free: map[string]bool{}, taint: map[string]bool{}}
	batchFiles = 1 + r.Intn(6)
	write(t, w.root+"/.cx-root", "1", 0)
	return w
}

// computer adds a computer with one or two hosts.
func (w *world) computer(i int, fat bool) *mcomp {
	n := fmt.Sprintf("c%d", i)
	c := &mcomp{name: n, base: w.dir + "/" + n, share: w.dir + "/" + n + "/claude-exchange", hosts: []string{n},
		rsync: w.r.Intn(2) == 0, fat: fat, off: w.r.Int63n(36000) - 18000}
	if _, err := exec.LookPath("rsync"); err != nil {
		c.rsync = false
	}
	if w.r.Intn(3) == 0 {
		c.hosts = append(c.hosts, n+"-b")
	}
	c.run = &mrun{root: w.root, dir: w.dir, rsync: c.rsync}
	write(w.t, c.share+"/.cx-root", "1", 0)
	w.comps = append(w.comps, c)
	return c
}

// models plays worlds: one small one, or as many as fit into CLAUDE_EXCHANGE_MODEL_SECS.
func models(t *testing.T, play func(seed int64, steps int) *world) {
	defer func(n int) { batchFiles = n }(batchFiles)
	secs, _ := strconv.Atoi(os.Getenv("CLAUDE_EXCHANGE_MODEL_SECS"))
	seed, _ := strconv.ParseInt(os.Getenv("CLAUDE_EXCHANGE_MODEL_SEED"), 10, 64)
	if secs == 0 && testing.Short() {
		t.Skip("short")
	}
	end := time.Now().Add(time.Duration(secs) * time.Second)
	for n := 0; n == 0 || time.Now().Before(end); n++ {
		steps := 40
		if secs == 0 {
			steps = 10
		}
		w := play(seed, steps)
		if w.bad > 0 {
			t.Errorf("seed %d:\n%s", seed, strings.Join(w.log, "\n"))
		}
		os.RemoveAll(w.dir)
		seed++
	}
}

func TestModel(t *testing.T) {
	models(t, func(seed int64, steps int) *world {
		w := newWorld(t, seed)
		w.fileDir, w.loss = w.r.Intn(2) == 0, w.r.Intn(2) == 0
		for i := range 2 + w.r.Intn(4) {
			w.computer(i, w.r.Intn(4) == 0)
		}
		for range 1 + w.r.Intn(4) {
			for range 10 + w.r.Intn(steps) {
				w.step()
			}
			w.say("--- check")
			if w.check(); w.bad > 0 {
				break
			}
		}
		return w
	})
}
