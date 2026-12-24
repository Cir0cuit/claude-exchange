package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

var testNow = time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

func TestHookCommand(t *testing.T) {
	tests := []struct {
		bin, goos, arg, want string
	}{
		// Bare when the path allows it: PowerShell would not run a quoted path.
		{"/home/u/.local/share/claude-exchange/claude-exchange", "linux", "session-start",
			`/home/u/.local/share/claude-exchange/claude-exchange hook session-start`},
		{`C:\Users\u\AppData\Local\claude-exchange\claude-exchange.exe`, "windows", "session-start",
			`C:/Users/u/AppData/Local/claude-exchange/claude-exchange.exe hook session-start`},
		{"/home/a b/.local/share/claude-exchange/claude-exchange", "linux", "session-end",
			`"/home/a b/.local/share/claude-exchange/claude-exchange" hook session-end`},
		{`C:\Users\A B\AppData\Local\claude-exchange\claude-exchange.exe`, "windows", "session-end",
			`"C:/Users/A B/AppData/Local/claude-exchange/claude-exchange.exe" hook session-end`},
	}
	for _, tc := range tests {
		got := hookCommand(tc.bin, tc.goos, tc.arg)
		if got != tc.want {
			t.Errorf("hookCommand(%q, %s) = %s, want %s", tc.bin, tc.goos, got, tc.want)
		}
		if !ours.HookCommand(got) {
			t.Errorf("%s is not recognised as ours", got)
		}
	}
	for _, other := range []string{"python restore.py env", "/opt/claude-exchange/other.sh", "claude-exchange hook session-start"} {
		if ours.HookCommand(other) {
			t.Errorf("%q recognised as ours", other)
		}
	}
}

// withoutOurs parses data and strips every claude-exchange hook the way a careful human
// would, independently of editHooks.
func withoutOurs(t *testing.T, data []byte) *ojson.Object {
	t.Helper()
	obj, err := ojson.ParseObject(data)
	must(t, err)
	hooks := obj.Object("hooks")
	for _, ev := range hooks.Keys() {
		var kept []any
		for _, e := range hooks.Array(ev) {
			cmd := e.(*ojson.Object).Array("hooks")[0].(*ojson.Object).String("command")
			if !strings.Contains(cmd, "claude-exchange") {
				kept = append(kept, e)
			}
		}
		if kept == nil {
			hooks.Delete(ev)
		} else {
			hooks.Set(ev, kept)
		}
	}
	if hooks != nil && hooks.Len() == 0 {
		obj.Delete("hooks")
	}
	return obj
}

func TestSettingsRealistic(t *testing.T) {
	cases := []struct {
		name, content, goos, bin string
	}{
		{"linux", linuxSettings, "linux", "/home/user/.local/share/claude-exchange/claude-exchange"},
		{"windows", windowsSettings, "windows", `C:\Users\user\AppData\Local\claude-exchange\claude-exchange.exe`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			writeFile(t, path, tc.content)
			orig, _ := ojson.ParseObject([]byte(tc.content))

			res, err := updateSettings(path, tc.bin, tc.goos, testNow, false)
			must(t, err)
			if !res.Changed || filepath.Base(res.Backup) != "settings.json.bak-exchange-20261219" {
				t.Fatalf("first install: %+v", res)
			}
			if readFile(t, res.Backup) != tc.content {
				t.Fatal("backup is not the original")
			}
			after := readFile(t, path)

			// The only semantic difference is our two entries.
			if !ojson.Equal(orig, withoutOurs(t, []byte(after))) {
				t.Fatalf("install changed more than the hooks:\n%s", after)
			}
			got, _ := ojson.ParseObject([]byte(after))
			wantKeys := orig.Keys()
			if !orig.Has("hooks") {
				wantKeys = append(wantKeys, "hooks")
			}
			if strings.Join(got.Keys(), ",") != strings.Join(wantKeys, ",") {
				t.Errorf("top-level key order changed: %v", got.Keys())
			}
			for _, he := range hookEvents {
				list := got.Object("hooks").Array(he.event)
				last := list[len(list)-1].(*ojson.Object)
				h := last.Array("hooks")[0].(*ojson.Object)
				if h.String("command") != hookCommand(tc.bin, tc.goos, he.arg) || h.String("type") != "command" {
					t.Errorf("%s entry: %s", he.event, string(mustMarshal(last)))
				}
				if v, _ := h.Get("timeout"); string(mustMarshal(v)) != "15" {
					t.Errorf("timeout = %v", v)
				}
			}
			// The existing SessionStart hooks stay, in front of ours.
			if tc.name == "windows" {
				ss := got.Object("hooks").Array("SessionStart")
				if len(ss) != 3 || ss[0].(*ojson.Object).String("matcher") != "startup" || ss[1].(*ojson.Object).String("matcher") != "resume" {
					t.Errorf("existing SessionStart hooks disturbed: %s", string(mustMarshal(ss)))
				}
			}
			// The untouched part keeps its exact text.
			if !strings.HasPrefix(after, tc.content[:strings.Index(tc.content, `"hooks"`)]) {
				t.Error("text before the hooks changed")
			}

			// A second install changes nothing.
			must(t, os.Remove(res.Backup))
			res2, err := updateSettings(path, tc.bin, tc.goos, testNow, false)
			must(t, err)
			if res2.Changed || readFile(t, path) != after || fileExists(res.Backup) {
				t.Fatalf("second install changed something: %+v", res2)
			}

			// Uninstall restores the original, byte for byte.
			res3, err := updateSettings(path, "", tc.goos, testNow.Add(24*time.Hour), false)
			must(t, err)
			if !res3.Changed {
				t.Fatal("uninstall did nothing")
			}
			if final := readFile(t, path); final != tc.content {
				t.Fatalf("uninstall did not restore the original:\n%s", final)
			}
		})
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestSettingsEdgeCases(t *testing.T) {
	bin := "/home/u/.local/share/claude-exchange/claude-exchange"
	t.Run("missing file is created", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		res, err := updateSettings(path, bin, "linux", testNow, false)
		must(t, err)
		if !res.Changed || res.Backup != "" {
			t.Fatalf("%+v", res)
		}
		obj, err := ojson.ParseObject([]byte(readFile(t, path)))
		must(t, err)
		if len(obj.Object("hooks").Array("SessionEnd")) != 1 {
			t.Fatal("SessionEnd missing")
		}
		res, err = updateSettings(path, "", "linux", testNow, false)
		must(t, err)
		if readFile(t, path) != "{}\n" {
			t.Fatalf("after uninstall: %q", readFile(t, path))
		}
	})
	t.Run("uninstall without file writes nothing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		res, err := updateSettings(path, "", "linux", testNow, false)
		must(t, err)
		if res.Changed || fileExists(path) {
			t.Fatal("created a file")
		}
	})
	t.Run("old entry replaced in place, duplicates removed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		writeFile(t, path, `{"hooks":{"SessionStart":[`+
			`{"hooks":[{"type":"command","command":"\"/home/old/.local/share/claude-exchange/cx\" hook session-start","timeout":15}]},`+
			`{"matcher":"x","hooks":[{"type":"command","command":"other"}]},`+
			`{"hooks":[{"type":"command","command":"\"/home/old2/.local/share/claude-exchange/claude-exchange\" hook session-start"}]}]}}`)
		_, err := updateSettings(path, bin, "linux", testNow, false)
		must(t, err)
		obj, _ := ojson.ParseObject([]byte(readFile(t, path)))
		ss := obj.Object("hooks").Array("SessionStart")
		if len(ss) != 2 {
			t.Fatalf("want 2 entries, got %s", string(mustMarshal(ss)))
		}
		if c := ss[0].(*ojson.Object).Array("hooks")[0].(*ojson.Object).String("command"); c != hookCommand(bin, "linux", "session-start") {
			t.Errorf("first entry = %s", c)
		}
	})
	t.Run("our hook shares a group with another hook", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		writeFile(t, path, `{"hooks":{"SessionEnd":[{"hooks":[{"type":"command","command":"keep-me"},{"type":"command","command":"\"/x/.local/share/claude-exchange/claude-exchange\" hook session-end"}]}]}}`)
		_, err := updateSettings(path, "", "linux", testNow, false)
		must(t, err)
		obj, _ := ojson.ParseObject([]byte(readFile(t, path)))
		list := obj.Object("hooks").Array("SessionEnd")
		if len(list) != 1 || len(list[0].(*ojson.Object).Array("hooks")) != 1 {
			t.Fatalf("got %s", string(mustMarshal(obj)))
		}
	})
	t.Run("a hook of something else with our name stays", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		content := `{
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "/opt/claude-exchange/claude-exchange hook session-start"
          }
        ]
      }
    ]
  }
}
`
		writeFile(t, path, content)
		_, err := updateSettings(path, bin, "linux", testNow, false)
		must(t, err)
		if !strings.Contains(readFile(t, path), "/opt/claude-exchange/claude-exchange hook session-start") {
			t.Error("install removed it")
		}
		_, err = updateSettings(path, "", "linux", testNow, false)
		must(t, err)
		if readFile(t, path) != content {
			t.Errorf("after uninstall:\n%s", readFile(t, path))
		}
	})
	t.Run("no final newline is kept", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		writeFile(t, path, "{\n  \"model\": \"opus\"\n}")
		_, err := updateSettings(path, bin, "linux", testNow, false)
		must(t, err)
		if strings.HasSuffix(readFile(t, path), "\n") {
			t.Error("a final newline was added")
		}
	})
	t.Run("dry run writes nothing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		writeFile(t, path, linuxSettings)
		res, err := updateSettings(path, bin, "linux", testNow, true)
		must(t, err)
		if !res.Changed || readFile(t, path) != linuxSettings || res.Backup != "" {
			t.Fatalf("%+v", res)
		}
	})
	for name, content := range map[string]string{
		"invalid JSON":         `{"model": `,
		"hooks not an object":  `{"hooks": []}`,
		"event not a list":     `{"hooks": {"SessionStart": {}}}`,
		"top level not object": `[1]`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			writeFile(t, path, content)
			if _, err := updateSettings(path, bin, "linux", testNow, false); err == nil {
				t.Fatal("no error")
			}
			if readFile(t, path) != content {
				t.Fatal("file changed despite the error")
			}
		})
	}
}
