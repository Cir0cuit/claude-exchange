package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrHelp is returned by ParseCLI when the user asked for --help.
var ErrHelp = errors.New("help requested")

// commands maps CLI command names to tool names (DESIGN §8).
var commands = []struct{ cmd, tool string }{
	{"status", "exchange_status"},
	{"sync", "exchange_sync"},
	{"diff", "exchange_diff"},
	{"decide", "exchange_decide"},
	{"search", "exchange_search"},
	{"sessions", "exchange_sessions"},
	{"transcript", "exchange_transcript"},
	{"remember", "exchange_remember"},
	{"tools", "exchange_tools"},
	{"tool-save", "exchange_tool_save"},
	{"handoff", "exchange_handoff"},
	{"inbox", "exchange_inbox"},
}

// ToolForCommand returns the tool behind a CLI command such as "search".
func ToolForCommand(cmd string) (string, bool) {
	for _, c := range commands {
		if c.cmd == cmd {
			return c.tool, true
		}
	}
	return "", false
}

// Commands lists the CLI commands that run a tool, in display order.
func Commands() []string {
	var out []string
	for _, c := range commands {
		out = append(out, c.cmd)
	}
	return out
}

// CLIArgs is a parsed tool command line.
type CLIArgs struct {
	Args  map[string]any
	Quiet bool // sync only: print nothing unless there is an error
	Wait  bool // sync only: wait for a running sync to finish, then sync
}

// ParseCLI turns `--key value`, `--key=value`, `--flag`, repeated or
// comma-separated array values, `--json '<object>'` and the tool's
// positional words into an argument object for Call. Dashes in keys are
// read as underscores (--from-line = --from_line).
func ParseCLI(toolName string, argv []string) (CLIArgs, error) {
	t := lookup(toolName)
	if t == nil {
		return CLIArgs{}, fmt.Errorf("%w %q", ErrUnknownTool, toolName)
	}
	schema := t.schema()
	res := CLIArgs{Args: map[string]any{}}
	var positional []string
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			positional = append(positional, argv[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "--") {
			if arg == "-h" {
				return res, ErrHelp
			}
			positional = append(positional, arg)
			continue
		}
		key, val, hasVal := strings.Cut(arg[2:], "=")
		key = strings.ReplaceAll(key, "-", "_")
		switch key {
		case "help":
			return res, ErrHelp
		case "quiet", "wait":
			if toolName != "exchange_sync" {
				return res, fmt.Errorf("--%s is only for cx sync", key)
			}
			if key == "quiet" {
				res.Quiet = true
			} else {
				res.Wait = true
			}
			continue
		case "json":
			if !hasVal {
				if i+1 >= len(argv) {
					return res, fmt.Errorf("--json needs an object, e.g. --json '{\"query\":\"x\"}'")
				}
				i++
				val = argv[i]
			}
			m, err := decodeObject(val)
			if err != nil {
				return res, fmt.Errorf("--json: %w", err)
			}
			for k, v := range m {
				res.Args[k] = v
			}
			continue
		}
		prop := schema.Properties[key]
		if prop == nil {
			return res, fmt.Errorf("unknown option --%s for cx %s; options: %s", strings.ReplaceAll(key, "_", "-"), commandFor(toolName), optionList(schema))
		}
		if prop.Type == "boolean" && !hasVal {
			if i+1 < len(argv) && (argv[i+1] == "true" || argv[i+1] == "false") {
				i++
				val = argv[i]
			} else {
				val = "true"
			}
			hasVal = true
		}
		if !hasVal {
			if i+1 >= len(argv) {
				return res, fmt.Errorf("--%s needs a value", strings.ReplaceAll(key, "_", "-"))
			}
			i++
			val = argv[i]
		}
		v, err := cliValue(key, prop, val)
		if err != nil {
			return res, err
		}
		if prop.Type == "array" {
			old, _ := res.Args[key].([]any)
			v = append(old, v.([]any)...)
		}
		res.Args[key] = v
	}
	if err := placePositional(t, schema, positional, res.Args); err != nil {
		return res, err
	}
	absolutePaths(toolName, res.Args)
	for _, k := range schema.Required {
		if _, ok := res.Args[k]; !ok {
			p := schema.Properties[k]
			what := p.Description
			if len(p.Enum) > 0 {
				what = "one of " + strings.Join(p.Enum, ", ")
			}
			return res, fmt.Errorf("cx %s needs --%s (%s)", commandFor(toolName), strings.ReplaceAll(k, "_", "-"), what)
		}
	}
	return res, nil
}

// absolutePaths resolves relative source paths of inbox put and tool-save
// against the working folder: a shell has one, unlike the MCP server, whose
// callers must give absolute paths.
func absolutePaths(toolName string, a map[string]any) {
	abs := func(v any) any {
		s, ok := v.(string)
		if !ok || s == "" || filepath.IsAbs(s) || strings.HasPrefix(s, "~") || strings.HasPrefix(s, "/") {
			return v
		}
		if p, err := filepath.Abs(s); err == nil {
			return p
		}
		return v
	}
	switch toolName {
	case "exchange_inbox":
		if list, ok := a["paths"].([]any); ok {
			for i := range list {
				list[i] = abs(list[i])
			}
		}
	case "exchange_tool_save":
		if list, ok := a["files"].([]any); ok {
			for _, f := range list {
				if m, ok := f.(map[string]any); ok {
					m["src"] = abs(m["src"])
				}
			}
		}
	}
}

func placePositional(t *tool, schema *Prop, words []string, out map[string]any) error {
	slots := t.positional
	for i, w := range words {
		if i >= len(slots) {
			if n := len(slots); n > 0 && schema.Properties[slots[n-1]].Type == "array" {
				out[slots[n-1]] = append(out[slots[n-1]].([]any), w)
				continue
			}
			return fmt.Errorf("unexpected argument %q for cx %s; pass values as --key value (options: %s)", w, commandFor(t.name), optionList(schema))
		}
		key := slots[i]
		if _, set := out[key]; set {
			return fmt.Errorf("%q given twice (as --%s and as a word)", key, key)
		}
		v, err := cliValue(key, schema.Properties[key], w)
		if err != nil {
			return err
		}
		out[key] = v
	}
	return nil
}

// cliValue converts one command-line string to the type the schema wants.
// Arrays come back as []any so repeated options can be appended.
func cliValue(key string, p *Prop, val string) (any, error) {
	opt := "--" + strings.ReplaceAll(key, "_", "-")
	switch p.Type {
	case "boolean":
		b, err := strconv.ParseBool(val)
		if err != nil {
			return nil, fmt.Errorf("%s takes true or false, got %q", opt, val)
		}
		return b, nil
	case "integer":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return nil, fmt.Errorf("%s takes a whole number, got %q", opt, val)
		}
		return n, nil
	case "object":
		return decodeObject(val)
	case "array":
		if p.Items.Type == "object" {
			if strings.HasPrefix(strings.TrimSpace(val), "{") {
				m, err := decodeObject(val)
				return []any{m}, err
			}
			// files: "src" or "src=dest"
			src, dest, _ := cutLast(val, "=")
			m := map[string]any{"src": src}
			if dest != "" {
				m["dest"] = dest
			}
			return []any{m}, nil
		}
		var out []any
		for _, part := range strings.Split(val, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out, nil
	}
	return val, nil
}

func cutLast(s, sep string) (string, string, bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

func decodeObject(s string) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, fmt.Errorf("not a JSON object: %q", short(s))
	}
	return m, nil
}

func commandFor(toolName string) string {
	for _, c := range commands {
		if c.tool == toolName {
			return c.cmd
		}
	}
	return toolName
}

func optionList(schema *Prop) string {
	var opts []string
	for _, n := range schema.names() {
		opts = append(opts, "--"+strings.ReplaceAll(n, "_", "-"))
	}
	if len(opts) == 0 {
		return "none"
	}
	return strings.Join(opts, ", ")
}

// Usage describes the CLI form of one tool command.
func Usage(toolName string) string {
	t := lookup(toolName)
	if t == nil {
		return ""
	}
	schema := t.schema()
	var b strings.Builder
	fmt.Fprintf(&b, "cx %s", commandFor(toolName))
	for _, p := range t.positional {
		fmt.Fprintf(&b, " [%s]", strings.ToUpper(p))
	}
	b.WriteString(" [--option value]…\n\n" + t.desc + "\n\nOptions:\n")
	for _, n := range schema.names() {
		p := schema.Properties[n]
		typ := p.Type
		if p.Type == "array" {
			typ = "list, repeat or use commas"
			if p.Items.Type == "object" {
				typ = "repeat; SRC or SRC=DEST or a JSON object"
			}
		}
		if p.Type == "object" {
			typ = "JSON object"
		}
		req := ""
		if contains(schema.Required, n) {
			req = ", required"
		}
		fmt.Fprintf(&b, "  --%s (%s%s): %s", strings.ReplaceAll(n, "_", "-"), typ, req, p.Description)
		if len(p.Enum) > 0 {
			fmt.Fprintf(&b, " [%s]", strings.Join(p.Enum, "|"))
		}
		b.WriteString("\n")
	}
	if toolName == "exchange_sync" {
		b.WriteString("  --quiet: print nothing unless there is an error; an exchange that is not available is no error then\n")
		b.WriteString("  --wait: for logout: when another sync is running, wait for it and then sync, a minute in all\n")
	}
	b.WriteString("  --json '<object>': pass every argument as one JSON object\n")
	return b.String()
}
