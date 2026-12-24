package search

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// Roles of the parts of a transcript line.
const (
	RoleUser       = "user"
	RoleAssistant  = "assistant"
	RoleToolUse    = "tool_use"
	RoleToolResult = "tool_result"
)

// entry is one decoded transcript line of type user or assistant.
type entry struct {
	Type             string          `json:"type"`
	Timestamp        string          `json:"timestamp"`
	Cwd              string          `json:"cwd"`
	SessionID        string          `json:"sessionId"`
	IsMeta           bool            `json:"isMeta"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	Message          json.RawMessage `json:"message"`
}

// part is one searchable piece of a line: a text, a tool call or a result.
type part struct {
	Role  string
	Tool  string          // tool name for tool_use
	Input json.RawMessage // raw input for tool_use
	Text  string
}

type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
}

// decodeEntry parses a transcript line. ok is false for invalid JSON and for
// line types other than user and assistant.
func decodeEntry(line []byte) (e entry, ok bool) {
	if json.Unmarshal(line, &e) != nil {
		return e, false
	}
	return e, e.Type == "user" || e.Type == "assistant"
}

func (e *entry) time() time.Time {
	t, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		return time.Time{}
	}
	return t
}

// parts splits the message content into searchable pieces, in order.
// Thinking and image blocks are left out.
func (e *entry) parts() []part {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(e.Message, &msg) != nil || len(msg.Content) == 0 {
		return nil
	}
	role := RoleUser
	if e.Type == "assistant" {
		role = RoleAssistant
	}
	var s string
	if json.Unmarshal(msg.Content, &s) == nil {
		return []part{{Role: role, Text: s}}
	}
	var blocks []block
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return nil
	}
	var out []part
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, part{Role: role, Text: b.Text})
		case "tool_use":
			out = append(out, part{Role: RoleToolUse, Tool: b.Name, Input: b.Input, Text: inputText(b.Input)})
		case "tool_result":
			out = append(out, part{Role: RoleToolResult, Text: resultText(b.Content)})
		}
	}
	return out
}

// isToolResultOnly reports whether every part is a tool result.
func isToolResultOnly(ps []part) bool {
	for _, p := range ps {
		if p.Role != RoleToolResult {
			return false
		}
	}
	return len(ps) > 0
}

// inputText renders a tool input as "key: value" lines in the original key
// order; strings are written as they are so they can be searched unescaped.
func inputText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	v, err := ojson.Parse(raw)
	if err != nil {
		return string(raw)
	}
	obj, isObj := v.(*ojson.Object)
	if !isObj {
		return valueText(v)
	}
	var sb strings.Builder
	for i, k := range obj.Keys() {
		if i > 0 {
			sb.WriteByte('\n')
		}
		val, _ := obj.Get(k)
		sb.WriteString(k)
		sb.WriteString(": ")
		sb.WriteString(valueText(val))
	}
	return sb.String()
}

func valueText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := ojson.MarshalCompact(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// compactInput is the one-line form of a tool call used by Render: the
// command, file, pattern or URL when there is one, else compact JSON.
func compactInput(raw json.RawMessage) string {
	v, err := ojson.Parse(raw)
	if err != nil {
		return oneLine(string(raw))
	}
	if obj, ok := v.(*ojson.Object); ok {
		for _, k := range []string{"command", "file_path", "path", "pattern", "url", "query", "description", "prompt"} {
			if s := obj.String(k); s != "" {
				return oneLine(s)
			}
		}
	}
	return oneLine(valueText(v))
}

// resultText is the text of a tool_result content: a string or an array of
// text blocks.
func resultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var texts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "image":
			texts = append(texts, "[image]")
		}
	}
	return strings.Join(texts, "\n")
}

// oneLine collapses all white space runs to single spaces.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
