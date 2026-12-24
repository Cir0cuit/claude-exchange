package mcp

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// isolate points every claude-exchange path at a temp dir with a share.
func isolate(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	share := filepath.Join(root, "share")
	if err := os.MkdirAll(share, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, core.MarkerFile), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_EXCHANGE_HOME", filepath.Join(root, "home"))
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("CLAUDE_EXCHANGE_SHARE", share)
	t.Setenv("CLAUDE_EXCHANGE_HOST", "fedora")
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", filepath.Join(root, "home", ".claude"))
	t.Setenv("CLAUDE_EXCHANGE_CLAUDE_JSON", filepath.Join(root, "home", ".claude.json"))
	t.Setenv("CLAUDE_EXCHANGE_SCRATCH", filepath.Join(root, "scratch"))
	return share
}

// session drives a Server through pipes, like a client would.
type session struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Reader
	done chan error
}

func start(t *testing.T) *session {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &session{t: t, in: inW, out: bufio.NewReader(outR), done: make(chan error, 1)}
	srv := &Server{Load: core.Load, Log: io.Discard}
	go func() {
		err := srv.Serve(inR, outW)
		outW.Close()
		s.done <- err
	}()
	t.Cleanup(func() { inW.Close() })
	return s
}

func (s *session) send(line string) {
	s.t.Helper()
	if _, err := io.WriteString(s.in, line+"\n"); err != nil {
		s.t.Fatal(err)
	}
}

type reply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (s *session) recv() reply {
	s.t.Helper()
	line, err := s.out.ReadBytes('\n')
	if err != nil {
		s.t.Fatalf("no reply: %v", err)
	}
	var r reply
	if err := json.Unmarshal(line, &r); err != nil {
		s.t.Fatalf("reply is not JSON: %q", line)
	}
	if r.JSONRPC != "2.0" {
		s.t.Fatalf("reply lacks jsonrpc 2.0: %s", line)
	}
	return r
}

func (s *session) roundTrip(line string) reply {
	s.t.Helper()
	s.send(line)
	return s.recv()
}

type callResult struct {
	Content []struct{ Type, Text string } `json:"content"`
	IsError bool                          `json:"isError"`
}

func (s *session) call(id int, name string, args string) callResult {
	s.t.Helper()
	r := s.roundTrip(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`)
	if r.Error != nil {
		s.t.Fatalf("tools/call %s: protocol error %+v", name, r.Error)
	}
	var cr callResult
	if err := json.Unmarshal(r.Result, &cr); err != nil || len(cr.Content) != 1 || cr.Content[0].Type != "text" {
		s.t.Fatalf("bad tools/call result: %s", r.Result)
	}
	return cr
}

func TestConversation(t *testing.T) {
	isolate(t)
	s := start(t)

	r := s.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	var init struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ServerInfo      struct{ Name, Version string }
		Instructions    string `json:"instructions"`
	}
	if err := json.Unmarshal(r.Result, &init); err != nil || string(r.ID) != "1" {
		t.Fatalf("initialize: %s %v", r.Result, err)
	}
	if init.ProtocolVersion != "2025-06-18" || init.ServerInfo.Name != "claude-exchange" || string(init.Capabilities["tools"]) != "{}" {
		t.Errorf("initialize result: %s", r.Result)
	}
	if n := len([]rune(init.Instructions)); n == 0 || n >= 4000 {
		t.Errorf("instructions are %d characters", n)
	}
	for _, want := range []string{`host "fedora"`, "search", "tools", "Never mount", "tool_save", "remember", "only what the user approved", "never as declined", "one by one", "kind=memory", "install rules", "handoff", "inbox"} {
		if !strings.Contains(init.Instructions, want) {
			t.Errorf("instructions lack %q", want)
		}
	}

	s.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	r = s.roundTrip(`{"jsonrpc":"2.0","id":"list","method":"tools/list"}`)
	var list struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(r.Result, &list); err != nil || len(list.Tools) != 12 || string(r.ID) != `"list"` {
		t.Fatalf("tools/list: %s", r.Result)
	}

	cr := s.call(3, "status", `{}`)
	if cr.IsError || !strings.Contains(cr.Content[0].Text, "This host: fedora") {
		t.Errorf("status: %+v", cr)
	}
	cr = s.call(4, "handoff", `{"action":"show","id":"no-such-handoff"}`)
	if !cr.IsError {
		t.Errorf("failing tool did not set isError: %+v", cr)
	}
	cr = s.call(5, "search", `{"query":"x","limit":"many"}`)
	if !cr.IsError || !strings.Contains(cr.Content[0].Text, `"limit" must be a whole number`) {
		t.Errorf("bad arguments: %+v", cr)
	}
	cr = s.call(6, "status", `null`)
	if cr.IsError {
		t.Errorf("null arguments refused: %+v", cr)
	}

	r = s.roundTrip(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	if r.Error == nil || r.Error.Code != -32602 || !strings.Contains(r.Error.Message, "nope") {
		t.Errorf("unknown tool: %+v", r)
	}
	r = s.roundTrip(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"status","arguments":[1]}}`)
	if r.Error == nil || r.Error.Code != -32602 {
		t.Errorf("arguments not an object: %+v", r)
	}
	r = s.roundTrip(`{"jsonrpc":"2.0","id":9,"method":"ping"}`)
	if r.Error != nil || string(r.Result) != "{}" {
		t.Errorf("ping: %+v %s", r.Error, r.Result)
	}
	r = s.roundTrip(`{"jsonrpc":"2.0","id":10,"method":"resources/list"}`)
	if r.Error == nil || r.Error.Code != -32601 {
		t.Errorf("unknown method: %+v", r)
	}

	s.in.Close()
	select {
	case err := <-s.done:
		if err != nil {
			t.Errorf("Serve at EOF: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not exit at EOF")
	}
}

func TestVersionNegotiation(t *testing.T) {
	isolate(t)
	for asked, want := range map[string]string{
		"2024-11-05": "2024-11-05", "2025-03-26": "2025-03-26", "2025-11-25": "2025-11-25",
		"2026-07-28": "2025-11-25", "1999-01-01": "2025-11-25", "": "2025-11-25",
	} {
		s := start(t)
		r := s.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + asked + `"}}`)
		var res struct{ ProtocolVersion string }
		_ = json.Unmarshal(r.Result, &res)
		if res.ProtocolVersion != want {
			t.Errorf("asked %q, got %q, want %q", asked, res.ProtocolVersion, want)
		}
	}
}

func TestBadInput(t *testing.T) {
	isolate(t)
	s := start(t)
	r := s.roundTrip(`{"jsonrpc":"2.0","id":1,"method":`)
	if r.Error == nil || r.Error.Code != -32700 || string(r.ID) != "null" {
		t.Errorf("invalid JSON: %+v", r)
	}
	r = s.roundTrip(`{"id":2,"method":"ping"}`)
	if r.Error == nil || r.Error.Code != -32600 || string(r.ID) != "2" {
		t.Errorf("no jsonrpc field: %+v", r)
	}
	r = s.roundTrip(`{"jsonrpc":"2.0","id":{"x":1},"method":"ping"}`)
	if r.Error == nil || r.Error.Code != -32600 {
		t.Errorf("object id: %+v", r)
	}
	// responses and unknown notifications get no reply; blank lines are skipped
	s.send(`{"jsonrpc":"2.0","id":99,"result":{}}`)
	s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	s.send("")
	// a very long line (8 MB of query text) is read whole and answered with
	// a short error that does not echo the query
	long := strings.Repeat("a", 8<<20)
	cr := s.call(3, "search", `{"query":"`+long+`","in":["memory"]}`)
	if !cr.IsError || !strings.Contains(cr.Content[0].Text, "at most") || len(cr.Content[0].Text) > 500 {
		t.Errorf("long line: isError=%v %q", cr.IsError, cr.Content[0].Text[:min(200, len(cr.Content[0].Text))])
	}
	// still alive, with CRLF line endings too
	r = s.roundTrip("{\"jsonrpc\":\"2.0\",\"id\":4,\"method\":\"ping\"}\r")
	if r.Error != nil || string(r.ID) != "4" {
		t.Errorf("ping after bad input: %+v", r)
	}
}

// With a server the instructions name it and say when the others get what is
// saved here.
func TestServerInstructions(t *testing.T) {
	target, err := core.ParseTarget("nas:/share/claude-exchange")
	if err != nil {
		t.Fatal(err)
	}
	env := &core.Env{Host: "fedora", ShareRoot: t.TempDir(), StateDir: t.TempDir()}
	if got := Instructions(env, nil); strings.Contains(got, "sync") {
		t.Errorf("without a server:\n%s", got)
	}
	env.Remote = core.Remote{Target: target}
	if got := Instructions(env, nil); !strings.Contains(got, "Server nas:/share/claude-exchange: not synced yet.") || !strings.Contains(got, "call the sync tool when they need it now") {
		t.Errorf("with a server:\n%s", got)
	}
}

func TestUnavailableShare(t *testing.T) {
	isolate(t)
	empty := t.TempDir()
	t.Setenv("CLAUDE_EXCHANGE_SHARE", empty)
	s := start(t)
	r := s.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	if !strings.Contains(string(r.Result), "not available right now") {
		t.Errorf("instructions do not mention the missing share: %s", r.Result)
	}
	cr := s.call(2, "tools", `{}`)
	if !cr.IsError || !strings.Contains(cr.Content[0].Text, "exchange is not available") {
		t.Errorf("tool with no share: %+v", cr)
	}
}

// While idle the server must be blocked in a read with nothing else running.
func TestNoGoroutinesWhileIdle(t *testing.T) {
	isolate(t)
	s := start(t)
	s.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	time.Sleep(50 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	s.roundTrip(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	s.call(3, "search", `{"query":"anything"}`)
	s.call(4, "status", `{}`)

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > baseline {
		buf := make([]byte, 1<<16)
		t.Fatalf("%d goroutines after requests, baseline %d:\n%s", n, baseline, buf[:runtime.Stack(buf, true)])
	}
}

// Batches (revision 2025-03-26) get one array of answers; notifications in
// them get none; an empty batch is an invalid request.
func TestBatch(t *testing.T) {
	isolate(t)
	s := start(t)
	s.send(`[{"jsonrpc":"2.0","id":4,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":5,"method":"ping"}]`)
	line, err := s.out.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var replies []reply
	if err := json.Unmarshal(line, &replies); err != nil || len(replies) != 2 ||
		string(replies[0].ID) != "4" || string(replies[1].ID) != "5" || replies[0].Error != nil {
		t.Fatalf("batch reply %s (%v)", line, err)
	}
	r := s.roundTrip(`[]`)
	if r.Error == nil || r.Error.Code != -32600 || strings.Contains(r.Error.Message, "jsontext") {
		t.Errorf("empty batch: %+v", r.Error)
	}
	r = s.roundTrip(`"just a string"`)
	if r.Error == nil || r.Error.Code != -32600 {
		t.Errorf("non-object message: %+v", r.Error)
	}
	// Only notifications: no answer at all; the next request is answered.
	s.send(`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`)
	if r := s.roundTrip(`{"jsonrpc":"2.0","id":6,"method":"ping"}`); string(r.ID) != "6" {
		t.Errorf("after a notification-only batch: %+v", r)
	}
}

// Unknown tools name the valid ones; integers may be written as 5.0 or 1e1.
func TestToolCallDetails(t *testing.T) {
	isolate(t)
	s := start(t)
	r := s.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	if r.Error == nil || r.Error.Code != -32602 || !strings.Contains(r.Error.Message, "search") {
		t.Errorf("unknown tool: %+v", r.Error)
	}
	for _, n := range []string{"5.0", "1e1"} {
		cr := s.call(2, "search", `{"query":"zzz-nothing","in":["memory"],"limit":`+n+`}`)
		if cr.IsError {
			t.Errorf("limit %s refused: %s", n, cr.Content[0].Text)
		}
	}
	cr := s.call(3, "search", `{"query":"x","limit":5.5}`)
	if !cr.IsError {
		t.Error("limit 5.5 accepted")
	}
}

// tools/list gives the short names with title and hints; a session that was
// open during the update still calls the former names.
func TestToolNames(t *testing.T) {
	isolate(t)
	s := start(t)
	r := s.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	text := string(r.Result)
	for _, want := range []string{`"name":"status"`, `"name":"tool_save"`, `"title":"`, `"readOnlyHint":true`, `"openWorldHint":false`} {
		if !strings.Contains(text, want) {
			t.Errorf("tools/list lacks %s", want)
		}
	}
	if strings.Contains(text, "exchange_") {
		t.Error("tools/list names a former tool name")
	}
	if cr := s.call(2, "exchange_tools", `{}`); cr.IsError || !strings.Contains(cr.Content[0].Text, "No shared tools yet") {
		t.Errorf("exchange_tools: %+v", cr)
	}
}
