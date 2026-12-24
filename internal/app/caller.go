package app

import (
	"strconv"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// caller is who called a tool. The hints in the output name the next call,
// and each caller writes that in another way.
type caller bool

const (
	fromMCP      caller = false // diff kind=memory page=2
	fromTerminal caller = true  // claude-exchange diff --kind memory --page 2
)

// call writes a call of a tool; kv holds argument names and values in turn. A
// value such as <id> or [ids you saved] is a place to fill in.
func (c caller) call(tool string, kv ...string) string {
	if c == fromMCP {
		for i := 0; i+1 < len(kv); i += 2 {
			tool += " " + c.arg(kv[i], kv[i+1])
		}
		return tool
	}
	words := []string{"claude-exchange", commandFor(tool)}
	var slots []string
	if t := lookup(tool); t != nil {
		slots = t.positional
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if len(slots) > 0 && slots[0] == kv[i] {
			words, slots = append(words, terminalValue(kv[i+1])), slots[1:]
			continue
		}
		words = append(words, c.arg(kv[i], kv[i+1]))
	}
	return strings.Join(words, " ")
}

// tool names a tool without arguments: "the sync tool", or the command.
func (c caller) tool(name string) string {
	if c == fromMCP {
		return "the " + name + " tool"
	}
	return c.call(name)
}

// arg writes one argument: show=all, or --show all.
func (c caller) arg(name, value string) string {
	if c == fromMCP {
		if name == "grep" && !strings.HasPrefix(value, "<") {
			value = strconv.Quote(value)
		}
		return name + "=" + value
	}
	opt := "--" + strings.ReplaceAll(name, "_", "-")
	if value == "true" {
		return opt
	}
	return opt + " " + terminalValue(value)
}

// terminalValue writes a value as one word of a shell, and a place to fill in
// without the characters that a shell reads itself.
func terminalValue(v string) string {
	switch {
	case strings.HasPrefix(v, "<"):
		return strings.ToUpper(strings.Trim(v, "<>"))
	case strings.HasPrefix(v, "["):
		return "ID,ID"
	}
	return core.ShellWord(v)
}
