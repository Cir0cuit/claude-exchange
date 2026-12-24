package ojson

import (
	"encoding/json"
	"strings"
	"testing"
)

// settingsFixture has the shape of a real Claude Code settings.json (as
// written by Claude Code: 2-space indent, trailing newline) with invented
// values.
const settingsFixture = `{
  "cleanupPeriodDays": 30,
  "env": {
    "EXAMPLE_CACHE": "1",
    "EXAMPLE_CACHE_TTL_S": "3600",
    "SOME_API_KEY": "fake-key-0000"
  },
  "model": "claude-test-model",
  "disableClaudeAiConnectors": true,
  "skillOverrides": {
    "anthropic-skills:docs": "off",
    "garden": "user-invocable-only"
  },
  "deniedMcpServers": [
    {
      "serverName": "example-denied"
    }
  ],
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "bash -c 'if [ \"$x\" -lt 3 ] && echo <ok> | grep \"&\"; then :; fi'",
            "timeout": 10
          }
        ]
      },
      {
        "matcher": "Edit|Write",
        "hooks": [
          {
            "type": "command",
            "command": "C:\\Users\\someone\\bin\\gauge.exe --tab\t--uni ✓ \u0001"
          }
        ]
      }
    ]
  },
  "enableWorkflows": true,
  "statusLine": {
    "type": "command",
    "command": "/home/someone/.claude/statusline.sh"
  },
  "enabledPlugins": {
    "example@marketplace": true,
    "other@synced": false
  },
  "extraKnownMarketplaces": {
    "example": {
      "source": {
        "source": "github",
        "repo": "someone/example"
      }
    }
  },
  "feedbackDrafts": "",
  "modelSettings": {
    "claude-test-model": {
      "effortLevel": "high",
      "autoCompactWindow": 1000000
    }
  },
  "ratios": [
    1.50,
    1e3,
    -0,
    12345678901234567890,
    0.1
  ],
  "emptyObject": {},
  "emptyList": [],
  "nothing": null,
  "autoCompactEnabled": false
}
`

func TestRoundTripIsByteIdentical(t *testing.T) {
	v, err := Parse([]byte(settingsFixture))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != settingsFixture {
		t.Errorf("round trip changed the document:\n%s", out)
	}
	// Semantically identical by encoding/json's view too.
	var a, b any
	json.Unmarshal([]byte(settingsFixture), &a)
	json.Unmarshal(out, &b)
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Error("round trip is not semantically identical")
	}
}

func TestRoundTripCompactInput(t *testing.T) {
	in := `{"b":1,"a":{"z":[1,2,{"y":"<&>"}],"c":"\u00e9\u2028"},"n":2.0}`
	v, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := MarshalCompact(v)
	want := "{\"b\":1,\"a\":{\"z\":[1,2,{\"y\":\"<&>\"}],\"c\":\"é\u2028\"},\"n\":2.0}"
	if string(out) != want {
		t.Errorf("compact = %s\nwant      %s", out, want)
	}
}

func TestEditKeepsOrder(t *testing.T) {
	obj, err := ParseObject([]byte(settingsFixture))
	if err != nil {
		t.Fatal(err)
	}
	keys := obj.Keys()

	obj.Set("model", "other-model") // existing: keeps position
	if got := obj.Keys(); strings.Join(got, ",") != strings.Join(keys, ",") {
		t.Errorf("Set of an existing key moved it: %v", got)
	}
	hooks := obj.Object("hooks")
	entry := NewObject()
	entry.Set("hooks", []any{map[string]any{"type": "command", "command": `"/x/claude-exchange/claude-exchange" hook session-start`, "timeout": 15}})
	if err := hooks.Append("SessionStart", entry); err != nil {
		t.Fatal(err)
	}
	if got := hooks.Keys(); strings.Join(got, ",") != "PreToolUse,SessionStart" {
		t.Errorf("hooks keys = %v", got)
	}
	if err := hooks.Append("SessionStart", NewObject()); err != nil || len(hooks.Array("SessionStart")) != 2 {
		t.Errorf("second Append: %v, %d", err, len(hooks.Array("SessionStart")))
	}
	if err := obj.Append("model", 1); err == nil {
		t.Error("Append to a string succeeded")
	}
	if !obj.Delete("feedbackDrafts") || obj.Delete("feedbackDrafts") || obj.Has("feedbackDrafts") {
		t.Error("Delete misbehaves")
	}
	env, err := obj.Ensure("env")
	if err != nil || env.String("EXAMPLE_CACHE") != "1" {
		t.Errorf("Ensure existing = %v, %v", env, err)
	}
	if _, err := obj.Ensure("model"); err == nil {
		t.Error("Ensure over a string succeeded")
	}
	fresh, _ := obj.Ensure("brandNew")
	fresh.Set("k", true)

	out, err := Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		`"model": "other-model",`,
		"    \"SessionStart\": [\n      {\n        \"hooks\": [\n          {\n            \"command\": \"\\\"/x/claude-exchange/claude-exchange\\\" hook session-start\",",
		"\"brandNew\": {\n    \"k\": true\n  }\n}\n",
		"1.50,\n    1e3,",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if strings.Index(s, `"cleanupPeriodDays"`) > strings.Index(s, `"model"`) {
		t.Error("key order lost")
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{"", "{", `{"a":1}x`, `{"a":}`, `[1,]`, `{"a":1}{"b":2}`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%q) succeeded", in)
		}
	}
	if _, err := ParseObject([]byte(`[1]`)); err == nil {
		t.Error("ParseObject of a list succeeded")
	}
	if v, err := Parse([]byte(" \n\"x\"\n")); err != nil || v != "x" {
		t.Errorf("scalar document = %v, %v", v, err)
	}
}

func TestDuplicateKeysLastWins(t *testing.T) {
	obj, err := ParseObject([]byte(`{"a":1,"b":2,"a":3}`))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := MarshalCompact(obj)
	if string(out) != `{"a":3,"b":2}` {
		t.Errorf("duplicates = %s", out)
	}
}

func TestEqualAndConversions(t *testing.T) {
	a, _ := Parse([]byte(`{"x":[1,{"y":2.0}],"z":"s"}`))
	b, _ := Parse([]byte(`{"z":"s","x":[1.0,{"y":2}]}`))
	c, _ := Parse([]byte(`{"z":"s","x":[1,{"y":3}]}`))
	if !Equal(a, b) || Equal(a, c) {
		t.Error("Equal misbehaves")
	}
	g, err := FromGo(struct {
		Name string `json:"name"`
		N    int    `json:"n"`
	}{"t", 5})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := MarshalCompact(g)
	if string(out) != `{"name":"t","n":5}` {
		t.Errorf("FromGo = %s", out)
	}
	plain := ToGo(a).(map[string]any)
	if plain["z"] != "s" {
		t.Errorf("ToGo = %v", plain)
	}
	// *Object inside a value handled by encoding/json, and decoded into.
	wrapped, err := json.Marshal(map[string]any{"o": a})
	if err != nil || string(wrapped) != `{"o":{"x":[1,{"y":2.0}],"z":"s"}}` {
		t.Errorf("json.Marshal with *Object = %s, %v", wrapped, err)
	}
	var into struct{ O *Object }
	if err := json.Unmarshal([]byte(`{"O":{"q":1,"p":2}}`), &into); err != nil || strings.Join(into.O.Keys(), ",") != "q,p" {
		t.Errorf("UnmarshalJSON = %v, %v", into.O, err)
	}
}

func TestNilObjectIsSafe(t *testing.T) {
	var o *Object
	if o.Len() != 0 || o.Has("a") || o.Object("a") != nil || o.Array("a") != nil || o.String("a") != "" || o.Delete("a") {
		t.Error("nil object accessors misbehave")
	}
	out, err := Marshal(o)
	if err != nil || string(out) != "{}\n" {
		t.Errorf("Marshal(nil object) = %q, %v", out, err)
	}
}
