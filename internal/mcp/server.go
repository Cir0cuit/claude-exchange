// Package mcp is the stdio MCP server of claude-exchange (DESIGN §9): newline-delimited
// JSON-RPC 2.0 on stdin/stdout, handled one request at a time. While idle
// it is blocked in a read: no timers, no goroutines.
package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/Cir0cuit/claude-exchange/internal/app"
	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// ServerName is the name in the initialize result.
const ServerName = "claude-exchange"

// Versions are the protocol revisions that use the initialize handshake,
// oldest first. Revision 2026-07-28 and later have no initialize request
// (the version travels in every request's _meta), so a client that asks
// for them in initialize gets the newest of these instead.
var Versions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// Server answers MCP requests. Load is called for every tools/call (and
// once for initialize), so a share mounted after the start is found.
type Server struct {
	Load func() (*core.Env, error)
	Log  io.Writer // stderr; nil discards
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var nullID = json.RawMessage("null")

// Serve reads requests from in until EOF and writes the responses to out.
// It returns nil at EOF and an error only when in or out fails.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 64<<10)
	w := bufio.NewWriter(out)
	for {
		line, err := r.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var resp any
			if trimmed[0] == '[' {
				if batch := s.handleBatch(trimmed); batch != nil {
					resp = batch
				}
			} else if r := s.handleLine(trimmed); r != nil {
				resp = r
			}
			if resp != nil {
				if werr := writeMessage(w, resp); werr != nil {
					return fmt.Errorf("cannot write to stdout: %w", werr)
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot read stdin: %w", err)
		}
	}
}

func writeMessage(w *bufio.Writer, resp any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(resp); err != nil { // Encode ends the line
		return err
	}
	return w.Flush()
}

func (s *Server) logf(format string, a ...any) {
	if s.Log != nil {
		fmt.Fprintf(s.Log, "claude-exchange mcp: "+format+"\n", a...)
	}
}

// handleBatch handles a JSON-RPC batch (an array of messages; revision
// 2025-03-26 requires it) and returns the array of responses, or nil when
// every element was a notification.
func (s *Server) handleBatch(line []byte) any {
	var msgs []json.RawMessage
	if err := json.Unmarshal(line, &msgs); err != nil {
		s.logf("invalid JSON: %v", err)
		return errResp(nullID, codeParse, "Parse error: the message is not valid JSON")
	}
	if len(msgs) == 0 {
		return errResp(nullID, codeInvalidRequest, "Invalid Request: empty batch")
	}
	var out []*response
	for _, m := range msgs {
		if r := s.handleLine(m); r != nil {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// handleLine handles one message and returns the response, or nil for a
// notification or a response from the client.
func (s *Server) handleLine(line []byte) (resp *response) {
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		s.logf("invalid JSON: %v", err)
		if json.Valid(line) {
			return errResp(nullID, codeInvalidRequest, "Invalid Request: a message must be a JSON object")
		}
		return errResp(nullID, codeParse, "Parse error: the message is not valid JSON")
	}
	id, hasID := msg["id"]
	rawMethod, hasMethod := msg["method"]
	if !hasMethod {
		if _, isResult := msg["result"]; isResult {
			return nil
		}
		if _, isErr := msg["error"]; isErr {
			return nil
		}
		return errResp(validIDOrNull(id), codeInvalidRequest, "Invalid Request: no method")
	}
	var method string
	if json.Unmarshal(rawMethod, &method) != nil || string(msg["jsonrpc"]) != `"2.0"` {
		if !hasID {
			return nil
		}
		return errResp(validIDOrNull(id), codeInvalidRequest, `Invalid Request: needs "jsonrpc":"2.0" and a string method`)
	}
	if !hasID {
		return nil // notifications (initialized, cancelled, …) need no answer
	}
	if !validID(id) {
		return errResp(nullID, codeInvalidRequest, "Invalid Request: id must be a string or a number")
	}
	defer func() {
		if r := recover(); r != nil {
			s.logf("internal error in %s: %v", method, r)
			resp = errResp(id, codeInternal, fmt.Sprintf("Internal error: %v", r))
		}
	}()
	result, rerr := s.dispatch(method, msg["params"])
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: id, Error: rerr}
	}
	data, err := json.Marshal(result)
	if err != nil {
		return errResp(id, codeInternal, "Internal error: "+err.Error())
	}
	return &response{JSONRPC: "2.0", ID: id, Result: data}
}

func validID(id json.RawMessage) bool {
	var v any
	if json.Unmarshal(id, &v) != nil {
		return false
	}
	switch v.(type) {
	case string, float64:
		return true
	}
	return false
}

func validIDOrNull(id json.RawMessage) json.RawMessage {
	if validID(id) {
		return id
	}
	return nullID
}

func errResp(id json.RawMessage, code int, msg string) *response {
	return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

func (s *Server) dispatch(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		return s.initialize(params), nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		return map[string]any{"tools": app.Tools()}, nil
	case "tools/call":
		return s.callTool(params)
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "Method not found: " + method}
}

func (s *Server) initialize(params json.RawMessage) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p) // a missing or odd params still gets an answer
	version := Versions[len(Versions)-1]
	for _, v := range Versions {
		if v == p.ProtocolVersion {
			version = v
		}
	}
	env, err := s.load()
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": ServerName, "version": core.Version},
		"instructions":    Instructions(env, err),
	}
}

func (s *Server) load() (*core.Env, error) {
	if s.Load == nil {
		return nil, errors.New("no environment loader")
	}
	return s.Load()
}

type toolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func textResult(text string, isError bool) toolResult {
	return toolResult{Content: []textContent{{Type: "text", Text: text}}, IsError: isError}
}

func (s *Server) callTool(params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: tools/call needs a tool name"}
	}
	args := map[string]any{}
	if len(p.Arguments) > 0 && string(p.Arguments) != "null" {
		dec := json.NewDecoder(bytes.NewReader(p.Arguments))
		dec.UseNumber()
		if err := dec.Decode(&args); err != nil || args == nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "Invalid params: arguments must be a JSON object"}
		}
	}
	env, err := s.load()
	if err != nil {
		return textResult(core.Truncate("claude-exchange cannot load its configuration: "+err.Error(), app.MaxOutput), true), nil
	}
	text, err := app.Call(env, p.Name, args)
	if errors.Is(err, app.ErrUnknownTool) {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	if err != nil {
		return textResult(err.Error(), true), nil
	}
	return textResult(text, false), nil
}
