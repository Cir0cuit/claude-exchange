//go:build !windows

package remote

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// The second model: whole computers with a mirror run. What must survive are
// transcripts (they grow; Claude Code deletes them after a while) and the
// present settings of each host. In some worlds two computers want one host
// name and take it from each other; only the last one that did may write its
// mirror on the server.

func mirrorOf(env *core.Env) func() error {
	return func() error { _, err := mirror.Run(env, mirror.Options{}); return err }
}

func TestMirrorChild(t *testing.T) {
	v := os.Getenv("CLAUDE_EXCHANGE_MODEL_MIRROR_CHILD")
	if v == "" {
		t.Skip("started by TestMirrorModel")
	}
	f := strings.Split(v, "|")
	batchFiles, _ = strconv.Atoi(f[5])
	env := menv(f[0], f[1], f[2], f[3])
	Sync(context.Background(), env, Options{Runner: &mrun{root: f[0], dir: f[1], rsync: f[4] == "true"}, Mirror: mirrorOf(env)})
}

type mworld struct {
	*world
	jsonl map[string]string            // host|name -> longest text that was in a mirror somewhere or is on its host
	conf  map[string]map[string]string // computer/host -> path -> text on the host
	went  bool                         // something was lost or restored
	rival *mcomp                       // it uses the name of the first host too
	// holder is the computer whose mirror of that name is on the server, claims
	// are those whose user took the name since.
	holder string
	claims map[string]bool
}

// shared reports whether two computers use the host name.
func (m *mworld) shared(h string) bool { return m.rival != nil && h == m.rival.hosts[0] }

// knows are the computers that use the shared name and know that they synced
// before.
func (m *mworld) knows() map[string]bool {
	out := map[string]bool{}
	if m.rival != nil {
		for _, c := range []*mcomp{m.comps[0], m.rival} {
			out[c.name] = len(core.OwnMirrorIDs(menv(m.root, c.base, m.rival.hosts[0], c.share).StateDir)) > 0
		}
	}
	return out
}

// hold finds out whose mirror of the shared name is on the server after a sync.
func (m *mworld) hold(before map[string]bool) {
	if m.rival == nil {
		return
	}
	h := m.rival.hosts[0]
	id, _ := core.ReadMirrorID(filepath.Join(m.root, "hosts", h))
	for _, c := range []*mcomp{m.comps[0], m.rival} {
		own := core.OwnMirrorIDs(menv(m.root, c.base, h, c.share).StateDir)
		if len(own) > 0 && !before[c.name] {
			m.claims[c.name] = true // its first sync cannot tell the two apart
		}
		if len(own) == 0 || own[0] != id || m.holder == c.name {
			continue
		}
		if m.holder != "" && !m.claims[c.name] {
			m.fail("%s has the name %s, but nobody gave it back", c.name, h)
		}
		m.holder, m.claims = c.name, map[string]bool{}
		m.say("  (%s holds the name %s now)", c.name, h)
	}
}

func tail4(s string) string {
	if len(s) > 12 {
		return "…" + s[len(s)-12:]
	}
	return s
}

func (m *mworld) roots() []string {
	l := []string{m.root}
	for _, c := range m.comps {
		l = append(l, c.share)
	}
	return l
}

// best is the longest text of a transcript or of a copy of it anywhere.
func best(roots []string, host, rel string) string {
	b := ""
	for _, r := range roots {
		l, _ := filepath.Glob(filepath.Join(r, "hosts", host, "claude", rel) + "*")
		for _, p := range l {
			if d, _ := os.ReadFile(p); len(d) > len(b) {
				b = string(d)
			}
		}
	}
	return b
}

func (m *mworld) msync(c *mcomp, h string, hook func(int, bool) error) Result {
	env := menv(m.root, c.base, h, c.share)
	sync := func(takeOver bool) (Result, string) {
		c.run.hook, c.run.n = hook, 0
		defer m.hold(m.knows())
		res, err := Sync(context.Background(), env, Options{Runner: c.run, TakeOver: takeOver, Mirror: func() error {
			_, err := mirror.Run(env, mirror.Options{TakeOver: takeOver})
			return err
		}})
		c.run.hook = nil
		m.say("%s/%s syncs: sent %d fetched %d removed %d hosts %v busy %v err %v / %v notes %v", c.name, h, res.Sent, res.Fetched, res.Removed, res.Hosts, res.Busy, res.Err, err, res.Notes)
		return res, fmt.Sprint(res.Notes, err)
	}
	res, told := sync(false)
	if strings.Contains(told, "copied home folder") || (strings.Contains(told, "goes on with it") && !m.shared(h)) {
		m.fail("%s sees another computer where there is none", h)
	}
	// A host that lost its state, and then meets a still older mirror of its
	// own, cannot prove that it is its own. The user does what the message
	// says.
	if strings.Contains(told, "take the name over with claude-exchange install --host "+h) && !m.shared(h) {
		res, _ = sync(true)
	}
	return res
}

// take is "claude-exchange install --host" by the user.
func (m *mworld) take(c *mcomp, h string) {
	env := menv(m.root, c.base, h, c.share)
	c.run.hook, c.run.n = nil, 0
	before := m.knows()
	if n := 1 + m.r.Intn(9); m.r.Intn(3) == 0 { // the line breaks
		c.run.hook = func(i int, _ bool) error {
			if i > n {
				return os.ErrClosed
			}
			return nil
		}
	}
	res, err := Sync(context.Background(), env, Options{Runner: c.run, TakeOver: true, Mirror: func() error {
		_, err := mirror.Run(env, mirror.Options{TakeOver: true})
		return err
	}})
	c.run.hook = nil
	m.agelocks(c)
	m.say("  hosts %v err %v / %v notes %v", res.Hosts, res.Err, err, res.Notes)
	m.hold(before)
}

func (m *mworld) mstep() {
	r := m.r
	c := m.comps[r.Intn(len(m.comps))]
	h := c.hosts[r.Intn(len(c.hosts))]
	env := menv(m.root, c.base, h, c.share)
	conf := m.conf[c.name+"/"+h]
	if m.shared(h) && r.Intn(6) == 0 {
		m.say("%s takes the name %s", c.name, h)
		m.claims[c.name] = true
		m.take(c, h)
		return
	}
	n := 100
	if m.fileDir {
		n = 88 // no restores and losses in this world
	}
	switch k := r.Intn(n); {
	case k < 30: // a session writes
		rel := fmt.Sprintf("projects/p%d/%s-%d.jsonl", r.Intn(2), c.name, r.Intn(4))
		full := filepath.Join(env.ClaudeDir, rel)
		m.next++
		old, _ := os.ReadFile(full)
		if len(old) == 0 && m.jsonl[h+"|"+rel] != "" {
			return // a session id is not used twice
		}
		txt := string(old) + fmt.Sprintf("%s line %d\n", h, m.next)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(txt), 0o644)
		m.stamp(c, full)
		m.jsonl[h+"|"+rel] = txt
		m.say("%s writes %s ( %d )", h, rel, m.next)
	case k < 36: // Claude Code cleans up a transcript that is in the mirror
		l, _ := filepath.Glob(filepath.Join(env.ClaudeDir, "projects/*/*"))
		if len(l) > 0 {
			p := l[r.Intn(len(l))]
			rel, _ := filepath.Rel(env.ClaudeDir, p)
			if best([]string{c.share}, h, rel) == m.jsonl[h+"|"+rel] {
				os.Remove(p)
				m.say("%s: %s is cleaned up", h, rel)
			}
		}
	case k < 50: // settings
		rel := []string{"CLAUDE.md", "agents/a.md", "skills/x/SKILL.md", "skills/y/SKILL.md", "commands/z.md"}[r.Intn(5)]
		full := filepath.Join(env.ClaudeDir, rel)
		if r.Intn(3) == 0 {
			os.RemoveAll(full)
			delete(conf, rel)
			m.say("%s removes %s", h, rel)
			return
		}
		m.next++
		txt := fmt.Sprintf("setting %d%s", m.next, strings.Repeat("s", r.Intn(4)))
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(txt), 0o644)
		m.stamp(c, full)
		conf[rel] = txt
		m.say("%s sets %s = %s", h, rel, txt)
	case k < 72:
		m.msync(c, h, nil)
	case k < 78:
		n, after := 1+r.Intn(16), r.Intn(2) == 0
		m.say("%s: the line breaks at %d after %v", h, n, after)
		m.msync(c, h, func(i int, a bool) error {
			if i > n || (i == n && a == after) {
				return os.ErrClosed
			}
			return nil
		})
		m.agelocks(c)
	case k < 84:
		cmd := exec.Command(os.Args[0], "-test.run=^TestMirrorChild$")
		cmd.Env = append(os.Environ(), "CLAUDE_EXCHANGE_MODEL_MIRROR_CHILD="+strings.Join([]string{m.root, c.base, h, c.share, fmt.Sprint(c.rsync), fmt.Sprint(batchFiles)}, "|"))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		before := m.knows()
		cmd.Start()
		pg := cmd.Process.Pid
		ms := r.Intn(300)
		time.Sleep(time.Duration(ms) * time.Millisecond)
		cmd.Process.Kill()
		cmd.Wait()
		for syscall.Kill(-pg, 0) == nil {
			time.Sleep(5 * time.Millisecond)
		}
		m.agelocks(c)
		m.say("%s: sync killed after %d ms", h, ms)
		m.hold(before)
		if len(core.OwnMirrorIDs(env.StateDir)) == 0 {
			// The very first run did not get to its manifest: what it copied
			// looks like files that somebody put there, which stay.
			m.went = true
		}
	case k < 88: // local only
		c.run.hook = nil
		m.msync(c, h, func(int, bool) error { return os.ErrClosed })
	case k < 90:
		c.snap = filepath.Join(m.dir, "snap-"+c.name)
		cp(m.t, c.share, c.snap)
		m.say("%s: backup of the folder", c.name)
	case k < 92:
		if c.snap != "" {
			cp(m.t, c.snap, c.share)
			m.agelocks(c)
			m.went = true
			m.say("%s: folder restored", c.name)
			m.mdrop()
		}
	case k < 94:
		m.ssnap = filepath.Join(m.dir, "snap-server")
		cp(m.t, m.root, m.ssnap)
		m.say("backup of the server")
	case k < 96:
		if m.ssnap != "" {
			cp(m.t, m.ssnap, m.root)
			m.went = true
			m.say("server restored")
			m.mdrop()
		}
	case k < 98:
		os.RemoveAll(c.share)
		os.MkdirAll(c.share, 0o755)
		os.WriteFile(c.share+"/.cx-root", []byte("1"), 0o644)
		m.went = true
		m.say("%s: folder lost", c.name)
		m.mdrop()
	default:
		os.RemoveAll(env.StateDir)
		m.went = true
		m.say("%s: state dir lost", h)
	}
}

// mdrop: what a restore took away is not expected any more.
func (m *mworld) mdrop() {
	for k, txt := range m.jsonl {
		h, rel, _ := strings.Cut(k, "|")
		b := best(m.roots(), h, rel)
		for _, c := range m.comps {
			if d, _ := os.ReadFile(filepath.Join(c.base, "home-"+h, ".claude", rel)); len(d) > len(b) {
				b = string(d)
			}
		}
		if b != txt {
			m.say("  (%s of %s: only %q is left)", rel, h, tail4(b))
			m.jsonl[k] = b
		}
	}
}

func (m *mworld) mcheck() {
	for round := 0; ; round++ {
		quiet := true
		for _, c := range m.comps {
			for _, h := range c.hosts {
				m.agelocks(c)
				res := m.msync(c, h, nil)
				if res.Sent+res.Fetched+res.Removed > 0 || len(res.Late) > 0 || res.Err != nil || res.Busy {
					quiet = false
				}
			}
		}
		if quiet {
			break
		}
		if round > 7 {
			m.fail("never quiet")
			break
		}
	}
	for _, k := range sortedKeys(m.jsonl) {
		h, rel, _ := strings.Cut(k, "|")
		if m.jsonl[k] == "" {
			continue
		}
		for _, root := range m.roots() {
			if b := best([]string{root}, h, rel); b != m.jsonl[k] {
				if (m.went || m.shared(h)) && best(m.roots(), h, rel) == m.jsonl[k] {
					continue // the last copy can be on one other computer
				}
				m.fail("LOST %s in %s: %q, want %q", k, root[len(m.dir):], tail4(b), tail4(m.jsonl[k]))
			}
		}
	}
	for install, conf := range m.conf {
		name, h, _ := strings.Cut(install, "/")
		if m.shared(h) && m.holder != name {
			continue
		}
		for _, root := range m.roots() {
			if m.shared(h) && ((name != m.rival.name && root == m.rival.share) || (name == m.rival.name && root == m.comps[0].share)) {
				continue // the mirror of the one that is refused
			}
			got := map[string]string{}
			top := filepath.Join(root, "hosts", h, "claude")
			filepath.WalkDir(top, func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					rel, _ := filepath.Rel(top, p)
					if !strings.HasPrefix(rel, "projects/") {
						b, _ := os.ReadFile(p)
						got[rel] = string(b)
					}
				}
				return nil
			})
			for p, x := range conf {
				if got[p] != x {
					m.fail("SETTING %s %s in %s: %q, want %q", h, p, root[len(m.dir):], got[p], x)
				}
			}
			for p := range got {
				if _, ok := conf[p]; !ok && !m.went && !m.shared(h) {
					m.fail("SETTING BACK %s %s in %s", h, p, root[len(m.dir):])
				}
			}
		}
	}
}

func TestMirrorModel(t *testing.T) {
	models(t, func(seed int64, steps int) *world {
		w := newWorld(t, seed)
		w.fileDir = w.r.Intn(2) == 0
		m := &mworld{world: w, jsonl: map[string]string{}, conf: map[string]map[string]string{}, claims: map[string]bool{}}
		for i := range 2 + w.r.Intn(2) {
			for _, h := range w.computer(i, false).hosts {
				m.conf[fmt.Sprintf("c%d/%s", i, h)] = map[string]string{}
			}
		}
		if w.fileDir && w.r.Intn(3) > 0 {
			m.rival = w.computer(len(w.comps), false)
			m.rival.hosts = m.comps[0].hosts[:1]
			m.conf[m.rival.name+"/"+m.rival.hosts[0]] = map[string]string{}
		}
		for range 1 + w.r.Intn(3) {
			for range 10 + w.r.Intn(steps) {
				m.mstep()
			}
			w.say("--- check")
			if m.mcheck(); w.bad > 0 {
				break
			}
		}
		return w
	})
}
