package items

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func mustLoadDecisions(t *testing.T, env *core.Env) map[string]Decision {
	t.Helper()
	m, err := loadDecisions(env)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSaveDecisions(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.env.StateDir, "decisions.json")

	// Nothing to record: nothing is written.
	if err := saveDecisions(f.env, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("an empty update created the file")
	}

	first := map[string]Decision{
		"setting:theme@windows":            {Decision: DecisionDeclined, Hash: "h1", At: "2026-12-19T10:00:00Z", Note: "no"},
		"setting:theme@debian":             {Decision: DecisionDeclined, Hash: "h1", At: "2026-12-19T10:00:00Z"},
		"setting:deniedMcpServers@windows": {Decision: DecisionDeclined, Hash: "h2", At: "2026-12-19T10:00:00Z", Elems: []string{"e1", "e2"}},
	}
	if err := saveDecisions(f.env, first); err != nil {
		t.Fatal(err)
	}
	if got := mustLoadDecisions(t, f.env); !reflect.DeepEqual(got, first) {
		t.Errorf("decisions = %+v", got)
	}

	// A later call adds and replaces; everything else stays.
	if err := saveDecisions(f.env, map[string]Decision{
		"setting:theme@debian": {Decision: DecisionMerged, Hash: "h3", At: "2026-12-20T10:00:00Z"},
		"skill:new@windows":    {Decision: DecisionLater, Hash: "h4", At: "2026-12-20T10:00:00Z"},
	}); err != nil {
		t.Fatal(err)
	}
	got := mustLoadDecisions(t, f.env)
	if len(got) != 4 || got["setting:theme@debian"].Decision != DecisionMerged || got["setting:theme@windows"].Note != "no" ||
		!reflect.DeepEqual(got["setting:deniedMcpServers@windows"].Elems, []string{"e1", "e2"}) {
		t.Errorf("after the second call: %+v", got)
	}

	// The file keeps its earlier layout; "elems" appears only where it is set.
	data, _ := os.ReadFile(path)
	if strings.Count(string(data), `"elems"`) != 1 || !strings.HasSuffix(string(data), "}\n") || !strings.Contains(string(data), "\n  \"setting:theme@debian\": {\n    \"decision\": \"merged\"") {
		t.Errorf("decisions.json:\n%s", data)
	}
	if core.LockHeld(f.env.StateDir, "decisions") {
		t.Error("the decisions lock is still held")
	}
	if left, _ := filepath.Glob(filepath.Join(f.env.StateDir, ".decisions.json.*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

// earlierDecision is the Decision struct of earlier versions of claude-exchange.
type earlierDecision struct {
	Decision string `json:"decision"`
	Hash     string `json:"hash"`
	At       string `json:"at"`
	Note     string `json:"note"`
}

func TestDecisionsFileWorksWithOldVersion(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.env.StateDir, "decisions.json")

	// A file written by an earlier version is read as it is, and stays free of "elems".
	writeFile(t, path, "{\n  \"setting:theme@windows\": {\n    \"decision\": \"declined\",\n    \"hash\": \"h1\",\n    \"at\": \"2026-12-19T10:00:00Z\",\n    \"note\": \"old\"\n  }\n}\n")
	got := mustLoadDecisions(t, f.env)
	if d := got["setting:theme@windows"]; d.Decision != DecisionDeclined || d.Hash != "h1" || d.Note != "old" || d.Elems != nil {
		t.Fatalf("earlier file read as %+v", got)
	}
	if err := saveDecisions(f.env, map[string]Decision{"setting:list@windows": {Decision: DecisionDeclined, Hash: "h2", At: "2026-12-19T11:00:00Z", Elems: []string{"e1"}}}); err != nil {
		t.Fatal(err)
	}

	// An earlier version reads the file this one wrote: same keys and fields, "elems" ignored.
	data, _ := os.ReadFile(path)
	old := map[string]earlierDecision{}
	if err := json.Unmarshal(data, &old); err != nil {
		t.Fatalf("an earlier version cannot read the file: %v", err)
	}
	want := map[string]earlierDecision{
		"setting:theme@windows": {"declined", "h1", "2026-12-19T10:00:00Z", "old"},
		"setting:list@windows":  {"declined", "h2", "2026-12-19T11:00:00Z", ""},
	}
	if !reflect.DeepEqual(old, want) {
		t.Errorf("an earlier version reads %+v", old)
	}
	if strings.Contains(string(data), `"elems": null`) || strings.Count(string(data), `"elems"`) != 1 {
		t.Errorf("elems written where there are none:\n%s", data)
	}
}

func TestSaveDecisionsDamagedFile(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.env.StateDir, "decisions.json")
	writeFile(t, path, `{"setting:theme@windows": `)
	err := saveDecisions(f.env, map[string]Decision{"a:b@c": {Decision: DecisionMerged}})
	if err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("error = %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != `{"setting:theme@windows": ` {
		t.Errorf("a damaged file was replaced: %s", data)
	}
	if core.LockHeld(f.env.StateDir, "decisions") {
		t.Error("the decisions lock is still held after an error")
	}
}

func TestSaveDecisionsManyWritersInOneProcess(t *testing.T) {
	f := newFixture(t)
	const writers = 24
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- saveDecisions(f.env, map[string]Decision{
				fmt.Sprintf("setting:k%d@windows", i): {Decision: DecisionDeclined, Hash: fmt.Sprint(i), At: "2026-12-19T10:00:00Z"},
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := mustLoadDecisions(t, f.env); len(got) != writers {
		t.Errorf("%d of %d decisions survived", len(got), writers)
	}
}

// TestSaveDecisionsChild is the second process of
// TestSaveDecisionsTwoProcesses; alone it does nothing.
func TestSaveDecisionsChild(t *testing.T) {
	id := os.Getenv("CLAUDE_EXCHANGE_TEST_SAVE_CHILD")
	if id == "" {
		t.Skip("helper process of TestSaveDecisionsTwoProcesses")
	}
	env, err := core.Load()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		key := fmt.Sprintf("setting:p%s-%d@windows", id, i)
		if err := saveDecisions(env, map[string]Decision{key: {Decision: DecisionDeclined, Hash: id, At: "2026-12-19T10:00:00Z"}}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSaveDecisionsTwoProcesses(t *testing.T) {
	f := newFixture(t)
	exe, err := os.Executable()
	if err != nil {
		t.Skip("cannot find the test program:", err)
	}
	const procs = 3
	var wg sync.WaitGroup
	outs := make([]string, procs)
	for p := 0; p < procs; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			cmd := exec.Command(exe, "-test.run=^TestSaveDecisionsChild$", "-test.count=1")
			cmd.Env = append(os.Environ(), fmt.Sprintf("CLAUDE_EXCHANGE_TEST_SAVE_CHILD=%d", p))
			out, err := cmd.CombinedOutput()
			if err != nil {
				outs[p] = fmt.Sprintf("%v\n%s", err, out)
			}
		}(p)
	}
	// This process writes at the same time.
	for i := 0; i < 8; i++ {
		key := fmt.Sprintf("setting:parent-%d@windows", i)
		if err := saveDecisions(f.env, map[string]Decision{key: {Decision: DecisionMerged, Hash: "p", At: "2026-12-19T10:00:00Z"}}); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	for p, out := range outs {
		if out != "" {
			t.Fatalf("process %d failed: %s", p, out)
		}
	}
	if got := mustLoadDecisions(t, f.env); len(got) != (procs+1)*8 {
		t.Errorf("%d decisions survived, want %d", len(got), (procs+1)*8)
	}
}

func TestSaveDecisionsWaitsForTheLock(t *testing.T) {
	f := newFixture(t)
	update := map[string]Decision{"setting:theme@windows": {Decision: DecisionDeclined, Hash: "h"}}

	// Another writer holds the lock for a moment: the call waits.
	release, err := core.Lock(f.env.StateDir, "decisions")
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(80 * time.Millisecond)
		release()
	}()
	start := time.Now()
	if err := saveDecisions(f.env, update); err != nil {
		t.Fatalf("did not wait for the lock: %v", err)
	}
	if took := time.Since(start); took < 60*time.Millisecond {
		t.Errorf("returned after %v, before the lock was released", took)
	}
	if got := mustLoadDecisions(t, f.env); len(got) != 1 {
		t.Errorf("decisions = %+v", got)
	}

	// The lock is never released: the call gives up with a plain error and
	// writes nothing.
	defer func(d time.Duration) { decisionsLockLimit = d }(decisionsLockLimit)
	decisionsLockLimit = 120 * time.Millisecond
	<-released
	unlock, err := core.Lock(f.env.StateDir, "decisions")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	err = saveDecisions(f.env, map[string]Decision{"skill:x@windows": {Decision: DecisionMerged, Hash: "h"}})
	if err == nil || !strings.Contains(err.Error(), "another claude-exchange process") {
		t.Errorf("error = %v", err)
	}
	if got := mustLoadDecisions(t, f.env); len(got) != 1 {
		t.Errorf("written without the lock: %+v", got)
	}
}

// One decision on a plugin records the plugin and the setting that comes
// with it in one write of the file.
func TestDecideRecordsTwinTogether(t *testing.T) {
	f := newFixture(t)
	f.mirror("windows", "settings.json", `{"enabledPlugins": {"tool@market": true}}`)
	f.mirror("windows", "plugins/installed_plugins.json", `{"version": 2, "plugins": {"tool@market": [{"scope": "user"}]}}`)
	if err := Decide(f.env, "plugin:tool@market", "windows", DecisionDeclined, "not now"); err != nil {
		t.Fatal(err)
	}
	got := mustLoadDecisions(t, f.env)
	p, s := got["plugin:tool@market@windows"], got["setting:enabledPlugins.tool@market@windows"]
	if len(got) != 2 || p.Decision != DecisionDeclined || s.Decision != DecisionDeclined || p.At != s.At || p.Note != "not now" || s.Note != "not now; part of plugin:tool@market" {
		t.Errorf("decisions = %+v", got)
	}
	if list := f.diff(Filter{}); len(list) != 0 {
		t.Errorf("still listed: %v", ids(list))
	}
}
