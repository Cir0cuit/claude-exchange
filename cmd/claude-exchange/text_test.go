package main

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/app"
	"github.com/Cir0cuit/claude-exchange/internal/mcp"
)

// The MCP instructions and the tool descriptions are compiled into the
// program and are what a session reads before it acts. These tests check
// those strings: they may only name tools that exist, and they must carry
// the two rules a review depends on: ask once, and an unanswered item is
// undecided, never declined. No test reads a document.

// flat puts a text on one line with single spaces, so a phrase is found
// wherever the lines happen to break.
func flat(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// toolParams maps every tool to the names of its arguments.
func toolParams() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, tool := range app.Tools() {
		params := map[string]bool{}
		for name := range tool.InputSchema.Properties {
			params[name] = true
		}
		out[tool.Name] = params
	}
	return out
}

var toolRE = regexp.MustCompile(`\bthe ([a-z_]+) tools?\b|\b([a-z_]+) kind=|\bone ([a-z_]+) call\b`)

func wantPhrases(t *testing.T, name, text string, phrases ...string) {
	t.Helper()
	one := flat(text)
	for _, p := range phrases {
		if !strings.Contains(one, p) {
			t.Errorf("%s lacks %q", name, p)
		}
	}
}

func refusePhrases(t *testing.T, name, text string, phrases ...string) {
	t.Helper()
	one := strings.ToLower(flat(text))
	for _, p := range phrases {
		if strings.Contains(one, strings.ToLower(p)) {
			t.Errorf("%s still says %q", name, p)
		}
	}
}

// oldWords are the instructions of 1.0 that made a review a string of
// questions, and wordings that would turn silence into a no.
var oldWords = []string{
	"one at a time", "item by item", "one item at a time", "never batch-approve",
	"approved each item", "unticked are declined", "unticked is declined",
	"pending item", "pending config", "plugin twin",
}

func TestInstructionsText(t *testing.T) {
	text := mcp.Instructions(nil, errors.New("no config"))
	tools := toolParams()
	named := toolRE.FindAllStringSubmatch(text, -1)
	if len(named) < 5 {
		t.Errorf("the MCP instructions name only %d tools", len(named))
	}
	for _, m := range named {
		if tool := m[1] + m[2] + m[3]; tools[tool] == nil {
			t.Errorf("the MCP instructions name the tool %s, which does not exist", tool)
		}
	}
	refusePhrases(t, "the MCP instructions", text, "exchange_")
	wantPhrases(t, "the MCP instructions", text,
		"ask the user once in groups", "apply only what the user approved",
		"one decide call", "Never ask about items one by one",
		"stays undecided: record it as later, never as declined",
		"diff kind=memory", "without questions to the user",
		"the user's own install rules")
	refusePhrases(t, "the MCP instructions", text, oldWords...)
}

func TestToolDescriptionsText(t *testing.T) {
	for _, tool := range app.Tools() {
		refusePhrases(t, tool.Name, tool.Description, append([]string{"exchange_"}, oldWords...)...)
		// The names are short and a mail server or a crypto exchange may be
		// connected too, so the first words say what the tool is about.
		if first := tool.Description[:min(120, len(tool.Description))]; !strings.Contains(first, "Claude Code") || !strings.Contains(first, "host") {
			t.Errorf("%s: the description does not start with the user's Claude Code hosts: %q", tool.Name, first)
		}
		for name, p := range tool.InputSchema.Properties {
			refusePhrases(t, tool.Name+" "+name, p.Description, oldWords...)
		}
	}
	tools := map[string]app.ToolDef{}
	for _, tool := range app.Tools() {
		tools[tool.Name] = tool
	}
	wantPhrases(t, "decide", tools["decide"].Description,
		"An item the user left unticked or did not answer is undecided: put it in later, never in declined")
	wantPhrases(t, "diff", tools["diff"].Description,
		"ask the user once in groups", "apply nothing without the user's approval")
}
