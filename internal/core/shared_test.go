package core

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadShared(t *testing.T) {
	path := filepath.Join(t.TempDir(), SharedFile)
	if s := readShared(path); s.Exists || s.Problem != "" || s.Skips("a") || s.IsBlocked("a") {
		t.Errorf("missing file: %+v", s)
	}
	for _, c := range []struct {
		name, text string
		want       SharedSettings
		problem    string
	}{
		{"full, with a BOM and an unknown key", "\ufeff" + `{"blocked":["Foo"],"skip":["a/b/","c*"],"tool_sections":["# Bar"],"later":{}}`,
			SharedSettings{Blocked: []string{"foo"}, Skip: []string{"a/b", "c*"}, ToolSections: []string{"# Bar"}}, ""},
		{"empty object", `{}`, SharedSettings{}, ""},
		{"null list", `{"skip":null}`, SharedSettings{}, ""},
		{"not JSON", `{"blocked":["foo"],}`, SharedSettings{}, "not a valid JSON object"},
		{"not an object", `["foo"]`, SharedSettings{}, "not a valid JSON object"},
		{"empty file", ``, SharedSettings{}, "not a valid JSON object"},
		{"one wrong list", `{"blocked":"foo","skip":["a"]}`, SharedSettings{Skip: []string{"a"}}, `"blocked" is not a list of texts`},
		{"empty words match nothing", `{"blocked":[""," "],"tool_sections":[""]}`, SharedSettings{}, "empty entry"},
		{"bad paths", `{"skip":["../x","/etc","a/../b","a\\b","C:/x","~/x","a//b",".","/","ok"]}`, SharedSettings{Skip: []string{"ok"}}, `"../x"`},
	} {
		if err := os.WriteFile(path, []byte(c.text), 0o644); err != nil {
			t.Fatal(err)
		}
		got := readShared(path)
		if !got.Exists || (got.Problem == "") != (c.problem == "") || !strings.Contains(got.Problem, c.problem) {
			t.Errorf("%s: problem %q, want %q", c.name, got.Problem, c.problem)
		}
		got.Exists, got.Problem = false, ""
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestSharedIsReadOnce(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, SharedFile)
	os.WriteFile(path, []byte(`{"blocked":["a"]}`), 0o644)
	e := &Env{ShareRoot: root, shared: &sharedCache{}}
	first := e.Shared()
	os.WriteFile(path, []byte(`{"blocked":["b"]}`), 0o644)
	if again := e.Shared(); !reflect.DeepEqual(first, again) || !again.IsBlocked("xAy") {
		t.Errorf("read again: %+v", again)
	}
	if s := (&Env{}).Shared(); s.Exists {
		t.Errorf("without an exchange: %+v", s)
	}
}

func TestSkips(t *testing.T) {
	s := SharedSettings{Skip: []string{"a/b", "log*", "p/*/x", "*.d/*-*-z"}}
	for rel, want := range map[string]bool{
		"a": false, "a/b": true, "a/b/c/d": true, "a/bc": false, "x/a/b": false, "A/b": false,
		"log": true, "logs/1": true, "my/logs": false,
		"p/q/x": true, "p/q/r/x": false, "p/x": false, "p/q/x/y": true,
		"m.d/1-2-z": true, "m.d/-z": false, "m.d/--z": true,
	} {
		if s.Skips(rel) != want {
			t.Errorf("Skips(%q) = %v", rel, !want)
		}
	}
}
