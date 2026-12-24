package items

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// compact writes a JSON value on one line, for comparing in tests.
func compact(t *testing.T, v any) string {
	t.Helper()
	data, err := ojson.MarshalCompact(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAdditionsListsAreSets(t *testing.T) {
	for _, tt := range []struct {
		name         string
		theirs, mine string
		adds         string
		onlyHere     int
	}{
		{"one entry is new", `["a", "b", "c"]`, `["c", "a"]`, `["b"]`, 0},
		{"only the order differs", `["b", "a"]`, `["a", "b"]`, `[]`, 0},
		{"their one entry is already among the three here", `["b"]`, `["a", "b", "c"]`, `[]`, 2},
		{"nothing is here yet", `["a", "b"]`, `[]`, `["a","b"]`, 0},
		{"nothing is there", `[]`, `["a"]`, `[]`, 1},
		{"an entry listed twice there is offered once", `["z", "a", "z"]`, `["a"]`, `["z"]`, 0},
		{"additions keep their order", `["z", "a", "y", "x"]`, `["a"]`, `["z","y","x"]`, 0},
		{"numbers and words are different entries", `[1, "1", true]`, `[1]`, `["1",true]`, 0},
	} {
		adds, hashes, onlyHere, ok := additions(mustJSON(t, tt.theirs), mustJSON(t, tt.mine), nil)
		if !ok {
			t.Errorf("%s: not compared", tt.name)
			continue
		}
		if got := compact(t, adds); got != strings.ReplaceAll(tt.adds, " ", "") || onlyHere != tt.onlyHere {
			t.Errorf("%s: adds %s, only here %d; want %s, %d", tt.name, got, onlyHere, tt.adds, tt.onlyHere)
		}
		if list := adds.([]any); len(hashes) != len(list) {
			t.Errorf("%s: %d hashes for %d additions", tt.name, len(hashes), len(list))
		} else {
			for i, x := range list {
				if hashes[i] != canonHash(x) {
					t.Errorf("%s: hash %d does not belong to addition %d", tt.name, i, i)
				}
			}
		}
	}
}

// One entry there, several here: nothing is new and nothing here is touched.
func TestAdditionsNeverRemove(t *testing.T) {
	var here []string
	for i := 0; i < 12; i++ {
		here = append(here, fmt.Sprintf(`{"serverName": "server-%d"}`, i))
	}
	mine := mustJSON(t, "["+strings.Join(here, ",")+"]")
	adds, hashes, onlyHere, ok := additions(mustJSON(t, `[{"serverName": "server-7"}]`), mine, nil)
	if !ok || len(adds.([]any)) != 0 || len(hashes) != 0 || onlyHere != 11 {
		t.Errorf("adds %v, hashes %v, only here %d, ok %v", adds, hashes, onlyHere, ok)
	}
	if countElements(mine) != 12 || countElements(mustJSON(t, `{"a": 1, "b": 2}`)) != 2 || countElements("x") != 0 {
		t.Error("countElements is wrong")
	}
}

func TestAdditionsRecordsAreNotSplit(t *testing.T) {
	mine := mustJSON(t, `[{"name": "x", "url": "one"}]`)
	// The same record with its keys in another order is the same entry.
	adds, _, _, ok := additions(mustJSON(t, `[{"url": "one", "name": "x"}]`), mine, nil)
	if !ok || len(adds.([]any)) != 0 {
		t.Errorf("key order made a record new: %v", adds)
	}
	// A record that differs in one member is a whole new entry, never a
	// change to the record that is here.
	adds, hashes, onlyHere, ok := additions(mustJSON(t, `[{"name": "x", "url": "two"}]`), mine, nil)
	if !ok || compact(t, adds) != `[{"name":"x","url":"two"}]` || len(hashes) != 1 || onlyHere != 1 {
		t.Errorf("changed record: adds %s, hashes %v, only here %d", compact(t, adds), hashes, onlyHere)
	}
}

func TestAdditionsDeclinedEntriesStayDeclined(t *testing.T) {
	mine := mustJSON(t, `["a"]`)
	_, offered, _, _ := additions(mustJSON(t, `["a", "z"]`), mine, nil)
	if len(offered) != 1 {
		t.Fatalf("offered = %v", offered)
	}
	// z was declined: it is not offered again, in any order.
	for _, theirs := range []string{`["a", "z"]`, `["z", "a"]`} {
		adds, hashes, _, ok := additions(mustJSON(t, theirs), mine, offered)
		if !ok || len(adds.([]any)) != 0 || len(hashes) != 0 {
			t.Errorf("%s after declining z: adds %v", theirs, adds)
		}
	}
	// A new entry y is offered alone.
	adds, hashes, _, _ := additions(mustJSON(t, `["y", "a", "z"]`), mine, offered)
	if compact(t, adds) != `["y"]` || len(hashes) != 1 {
		t.Errorf("after a new entry: adds %s", compact(t, adds))
	}
	// Declining y as well keeps z declined.
	both := mergeElems(offered, hashes)
	if len(both) != 2 || both[0] > both[1] {
		t.Fatalf("mergeElems = %v", both)
	}
	if adds, _, _, _ := additions(mustJSON(t, `["y", "a", "z"]`), mine, both); len(adds.([]any)) != 0 {
		t.Errorf("after declining both: adds %v", adds)
	}
	if got := mergeElems(nil, nil); got != nil {
		t.Errorf("mergeElems of nothing = %v", got)
	}
	if got := mergeElems([]string{"b", "a"}, []string{"a"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("mergeElems = %v", got)
	}
}

func TestAdditionsModelSettingsMembers(t *testing.T) {
	mine := mustJSON(t, `{"opus": {"effort": "high"}, "haiku": {"effort": "low"}}`)
	// Every member is here; a member with another value is not an addition.
	adds, hashes, onlyHere, ok := settingAdditions("modelSettings", mustJSON(t, `{"opus": {"effort": "max"}}`), mine, nil)
	if !ok || adds.(*ojson.Object).Len() != 0 || len(hashes) != 0 || onlyHere != 1 {
		t.Errorf("all members here: adds %s, hashes %v, only here %d, ok %v", compact(t, adds), hashes, onlyHere, ok)
	}
	// A member missing here is offered, alone.
	theirs := mustJSON(t, `{"opus": {"effort": "max"}, "sonnet": {"effort": "medium"}}`)
	adds, hashes, _, ok = settingAdditions("modelSettings", theirs, mine, nil)
	if !ok || compact(t, adds) != `{"sonnet":{"effort":"medium"}}` || len(hashes) != 1 {
		t.Errorf("missing member: adds %s, hashes %v", compact(t, adds), hashes)
	}
	if want := canonHash([]any{"sonnet", mustJSON(t, `{"effort": "medium"}`)}); hashes[0] != want {
		t.Errorf("member hash = %s, want the hash of [key, value] %s", hashes[0], want)
	}
	// Once declined, that member is not offered again; with another value
	// it is.
	if adds, _, _, _ := settingAdditions("modelSettings", theirs, mine, hashes); adds.(*ojson.Object).Len() != 0 {
		t.Errorf("declined member offered again: %s", compact(t, adds))
	}
	changed := mustJSON(t, `{"sonnet": {"effort": "high"}}`)
	if adds, _, _, _ := settingAdditions("modelSettings", changed, mine, hashes); adds.(*ojson.Object).Len() != 1 {
		t.Errorf("declined member with a new value not offered: %s", compact(t, adds))
	}
}

func TestSettingAdditionsOnlySplitsWhatMaySplit(t *testing.T) {
	for _, tt := range []struct {
		key, theirs, mine string
		ok                bool
	}{
		{"deniedMcpServers", `[{"serverName": "a"}]`, `[]`, true},
		{"modelSettings", `{"a": 1}`, `{}`, true},
		// A record setting is one value.
		{"attribution", `{"commit": "", "pr": ""}`, `{"commit": "x"}`, false},
		{"worktree", `{"baseRef": "fresh"}`, `{}`, false},
		{"env.modelSettings", `{"a": 1}`, `{}`, false},
		// Scalars and mixed types are never split.
		{"model", `"opus"`, `"sonnet"`, false},
		{"deniedMcpServers", `["a"]`, `"a"`, false},
		{"deniedMcpServers", `"a"`, `["a"]`, false},
		{"modelSettings", `{"a": 1}`, `["a"]`, false},
		{"modelSettings", `["a"]`, `{"a": 1}`, false},
		{"x", `null`, `null`, false},
	} {
		if _, _, _, ok := settingAdditions(tt.key, mustJSON(t, tt.theirs), mustJSON(t, tt.mine), nil); ok != tt.ok {
			t.Errorf("%s: %s against %s: compared by element = %v, want %v", tt.key, tt.theirs, tt.mine, ok, tt.ok)
		}
	}
}
