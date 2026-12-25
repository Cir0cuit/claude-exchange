// Package app holds the exchange tools (DESIGN §8): one handler per tool,
// shared by the MCP server and the CLI. Every handler returns compact plain
// text written for a model to read.
package app

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/items"
	"github.com/Cir0cuit/claude-exchange/internal/search"
)

// MaxOutput is the most characters a tool returns; longer output is cut
// with a line saying how to narrow it.
const MaxOutput = 20000

// maxTranscriptChars keeps a transcript page and its continuation line under
// MaxOutput, so a page is never cut without saying where to go on. Larger
// max_chars values (DESIGN §5 allows up to 40000) are lowered to it.
const maxTranscriptChars = 19000

// ErrUnknownTool is wrapped by Call for a tool name that does not exist.
var ErrUnknownTool = errors.New("unknown tool")

type tool struct {
	name   string
	title  string
	desc   string
	hints  *Hints
	params []param
	run    func(env *core.Env, a request) (string, error)
	narrow string // how to get shorter output, shown when it is cut
	// positional lists the arguments the CLI fills from bare words, in order.
	positional []string
}

func (t *tool) schema() *Prop { return object("", t.params...) }

// The hints of the tools, true to what they do. A tool that only reads
// still writes caches in the state folder of this host.
var (
	reads = &Hints{ReadOnly: true, Idempotent: true}
	// replaces: something is removed or replaced and no copy of it is kept.
	replaces = &Hints{Destructive: true, Idempotent: true}
)

// registry is filled at start: the tools themselves look calls up in it.
var registry []*tool

func init() { registry = buildRegistry() }

func buildRegistry() []*tool {
	kinds := append([]string{"all"}, items.AllKinds()...)
	return []*tool{
		{
			name:  "status",
			title: "Status of the Claude Code hosts",
			hints: reads,
			desc: "Overview of this user's Claude Code hosts (the installs on their computers and operating systems) and of the exchange, the folder that connects them: last sync of each host, the server and what is wrong with it, files changed on two hosts at once, free space, what is to review, open handoffs, inbox and versions. " +
				"Use it first when the user asks about the exchange or another host, or when another tool of this server reports a problem.",
			run:    runStatus,
			narrow: "the overview is complete; use the tools diff, handoff and inbox for details",
		},
		{
			name:  "sync",
			title: "Sync this host",
			hints: replaces, // the mirror drops config files that are gone here
			desc: "Sync this Claude Code host now with the user's other hosts: mirror its Claude data (config, transcripts, memory, scratch) to the exchange, the folder they share, so they see the latest state. " +
				"When this host has a server for the exchange, it also sends the changes there and fetches those of the other hosts. " +
				"Use it after saving something the user wants on another host right away, and to fetch what another computer has just sent; it also runs on a timer and at session start and end.",
			params: []param{
				boolean("verify", "compare against the files on the exchange instead of trusting the local manifest (slower; use when the mirror looks wrong)"),
				boolean("local", "leave the server out and only mirror to the exchange on this computer"),
			},
			run:    runSync,
			narrow: "the details list every error; fix the first ones and sync again",
		},
		{
			name:  "diff",
			title: "Compare setups",
			hints: reads,
			desc: "Compare the Claude Code setup of this host with the user's other hosts and list what is missing here (CLAUDE.md sections, settings, skills, agents, commands, rules, plugins, MCP servers, hook scripts), or what another host removed and this one still has, already sorted by claude-exchange: only real choices are listed, grouped by kind, then one line of information and a count of what was left out (show=all lists it); an item of which the hosts have different versions is one item, with the difference between them; with item, one item in full. " +
				"Use it when the user wants to review or merge config from another host (skill /claude-exchange): prepare a recommendation for each item, ask the user once in groups, and apply nothing without the user's approval.",
			params: []param{
				enum("kind", "only one kind of item, or all (every kind except memory); memory lists the memory notes of other hosts that are still to sort", kinds...),
				str("host", "only what comes from this other host; with item, that host's version of it"),
				enum("show", "ask (default) lists what is to review; all also lists, line by line and with the reason, what is only information and what claude-exchange left out", "ask", "all"),
				boolean("include_decided", "also list what was decided before (merged, declined, or noted as seen); implies show=all"),
				integer("page", "with kind=memory: which page of the list to show (default 1); the last line of a page names the next one", 1, 1000),
				str("item", "an item id from the list, e.g. skill:pdf-tools: shows it in full, with why it is listed, what comes with it, how the versions of the hosts differ, the diff and where to apply it"),
			},
			run:        runDiff,
			narrow:     "pass kind and host to narrow the list, or item for one item",
			positional: []string{"item"},
		},
		{
			name:  "decide",
			title: "Record decisions",
			hints: replaces, // an earlier decision and its note
			desc: "Record what the user decided about the setup differences between their Claude Code hosts, the items that the diff tool listed, in one call: merged (after you applied them), declined and later each take a list of item ids; one id covers every version of the item that was shown, on every host, and everything that comes with it (the hooks of a skill, the setting that switches a plugin on): declined declines them all, and merged settles the versions that you did not bring here. A version that was not shown is asked separately. Name the item itself: the id of something that only comes with it is not recorded. " +
				"Use it once after the user answered the grouped prompt. An item the user left unticked or did not answer is undecided: put it in later, never in declined. " +
				"Also use it once for the memory notes of other hosts, which you sort yourself (listed by the diff tool with kind=memory): kind=memory, merged for the notes you saved as shared notes, rest=declined for every other note on the list.",
			params: []param{
				strList("merged", "ids of the items the user approved and you have applied on this host; of an item with several versions, <id>@<host> names the one you brought here (without it: the one listed first); for an item that another host removed: you removed it here too"),
				strList("declined", "ids of the items the user said no to; only an explicit no counts, and it covers every version that was shown; for an item that another host removed: this host keeps it"),
				strList("later", "ids of the items the user left unticked, did not answer or wants to decide later; they stay on the list"),
				str("note", "optional reason, kept with every decision of this call (with the merged and declined ones too, so do not use it for the reason of one item)"),
				boolean("dismiss_info", "note the items listed under \"For information\" as seen. It is a mark, not a decision: they are mentioned again when they change, and listed again when they become a choice"),
				enum("kind", "memory: this call records memory notes of other hosts; the ids in merged, declined and later are then all memory notes", items.KindMemory),
				enum("rest", "with kind=memory: what to record for every note on the list that you did not name. declined = you read every page and these are not worth sharing; later = not sorted yet, they stay on the list", items.DecisionDeclined, items.DecisionLater),
				str("item", "older form, one item per call: the item id exactly as the diff tool printed it, e.g. claude_md:mount-rules; needs decision"),
				str("host", "with item: only that host's copy (default: every host that has the item)"),
				enum("decision", "with item: merged = applied here; declined = the user said no; later = undecided, stays on the list", items.DecisionMerged, items.DecisionDeclined, items.DecisionLater),
			},
			run:        runDecide,
			positional: []string{"item", "decision"},
		},
		{
			name:  "search",
			title: "Search all hosts",
			hints: reads,
			desc: "Search the user's Claude Code hosts (this one and their other computers and operating systems): session transcripts, prompt history, shared memory and shared tools, and optionally scratch files and config. " +
				"Use it before recreating a script, tool or fix that may already exist on another host, and when the user refers to work done \"on Windows\", \"on Debian\" or in an earlier session.",
			params: []param{
				str("query", "text to find (case-insensitive), or a Go regular expression with regex=true").req(),
				boolean("regex", "treat query as a regular expression"),
				strList("in", "areas to search; default transcripts, history, memory, tools", search.InTranscripts, search.InHistory, search.InMemory, search.InTools, search.InScratch, search.InConfig),
				strList("hosts", "only these hosts (default: this host and every host on the exchange)"),
				str("project", "only sessions of this project path (or part of it)"),
				str("since", "only results from this date on, YYYY-MM-DD"),
				integer("limit", "most hits to return (default 20)", 1, 100),
			},
			run:        runSearch,
			narrow:     "lower limit, or narrow with hosts, in, project or since",
			positional: []string{"query"},
		},
		{
			name:  "sessions",
			title: "List sessions",
			hints: reads,
			desc: "List Claude Code sessions (newest first) of this host or of the user's other hosts, with their first prompt, time span and size. " +
				"Use it to find a session to read with the transcript tool when search words are not known.",
			params: []param{
				str("host", "only this host (default: every host)"),
				str("project", "only sessions of this project path (or part of it)"),
				str("since", "only sessions active from this date on, YYYY-MM-DD"),
				integer("limit", "most sessions to list (default 20)", 1, 200),
			},
			run:        runSessions,
			narrow:     "lower limit, or narrow with host, project or since",
			positional: []string{"host"},
		},
		{
			name:  "transcript",
			title: "Read a session",
			hints: reads,
			desc: "Read the transcript of a Claude Code session on this host or on one of the user's other hosts as plain text, page by page. " +
				"Use it after the search or sessions tool to see how something was done there.",
			params: []param{
				str("host", "host the session ran on (default: this host)"),
				str("session", "session id (or a unique prefix of 6+ characters, or agent-<id> for a subagent) as printed by the search and sessions tools").req(),
				integer("from_line", "transcript line to start from (the continuation line tells you)", 1, 1<<30),
				integer("max_chars", fmt.Sprintf("most characters to return (default 12000; at most %d per page, larger values are lowered)", maxTranscriptChars), 1, 1<<30),
				str("grep", "keep only entries containing this text, with one entry of context either side"),
				boolean("results", "include the first 400 characters of every tool result"),
			},
			run:        runTranscript,
			narrow:     "lower max_chars or use grep",
			positional: []string{"session"},
		},
		{
			name:  "remember",
			title: "Shared memory",
			hints: replaces, // a memory of the same name; forget keeps a copy
			desc: "Save a fact to the memory that all of this user's Claude Code hosts share and see at session start, or forget one. " +
				"Use it for facts that hold on every host (the user's preferences, lessons learned). Facts about the hardware hold only for the hosts on that same computer: share them only when it has more than one host, and name the computer in the description. Keep facts about one host in normal memory.",
			params: []param{
				str("name", "kebab-case name, e.g. ntfs-share-permissions; an existing name is replaced"),
				str("description", "one line saying what the memory is about; shown in every session's index"),
				enum("type", "kind of memory (default: keep the old type, or reference)", "user", "feedback", "project", "reference"),
				str("body", "the memory text (markdown)"),
				str("forget", "name of a shared memory to remove instead (moved to memory/.trash/)"),
			},
			run: runRemember,
		},
		{
			name:  "tools",
			title: "Shared tools",
			hints: reads,
			desc: "List the scripts and small programs that Claude Code sessions on any of the user's hosts saved for all of them, with how to run them and where their files are. " +
				"Use it before writing a script or tool that may already exist, and when the user mentions a tool made on another host.",
			params:     []param{str("query", "only tools whose name, description or notes contain this text")},
			run:        runTools,
			narrow:     "pass a query",
			positional: []string{"query"},
		},
		{
			name:  "tool_save",
			title: "Save a shared tool",
			hints: replaces, // the manifest, and the version before the previous one
			desc: "Save a reusable tool or script you created for all of the user's Claude Code hosts (its files and a manifest: what it does, how to run it, dependencies), so sessions on every host can find and reuse it. " +
				"Use it whenever you build something reusable, and again with tested=true when it was confirmed working on this host.",
			params: []param{
				str("name", "tool name, kebab-case, e.g. title-card").req(),
				str("description", "one line: what the tool does"),
				str("entry", "main file, relative to the tool folder, e.g. title.py"),
				str("language", "e.g. python, bash, powershell, go"),
				str("run", "how to run it, e.g. python3 title.py --in IMAGE"),
				strList("os", "operating systems it works on", "linux", "windows"),
				str("interpreter", "interpreter or runtime needed, e.g. python3.12"),
				objParam("deps", object("what it needs besides its own files",
					strList("python", "pip packages"), strList("npm", "npm packages"), strList("programs", "programs that must be installed"))),
				str("params", "its parameters and options"),
				str("side_effects", "what it changes on the system, if anything"),
				str("notes", "anything a later user must know"),
				str("origin_session", "the session id that made it"),
				str("status", "reusable (default), experimental or deprecated"),
				objList("files", "files or folders to copy into the tool folder", object("one file or folder",
					str("src", "absolute local path of a file or folder").req(),
					str("dest", "path inside the tool folder (default: the base name of src; . copies a folder's contents)"))),
				boolean("tested", "record that the tool worked on this host today"),
			},
			run: runToolSave,
		},
		{
			name:  "handoff",
			title: "Task handoffs",
			hints: &Hints{}, // close only adds the outcome; create twice makes two
			desc: "Hand a task to a Claude Code session on another of the user's hosts: create, list, show or close handoffs, briefs with which that session continues the task (goal, procedure, rules, lessons). " +
				"Use it when work must continue on another host, and to pick up or close handoffs addressed to this one.",
			params: []param{
				enum("action", "what to do", "create", "list", "show", "close").req(),
				str("title", "create: short title"),
				str("to", "create: target host name or all (default all); list: only handoffs for this host"),
				str("body", "create: the brief in markdown: goal, what was done, procedure, rules, lessons"),
				str("id", "show/close: the handoff id as listed"),
				str("note", "close: the outcome, appended under ## Outcome"),
				enum("status", "list: open (default), done or all", bank.StatusOpen, bank.StatusDone, "all"),
			},
			run:        runHandoff,
			narrow:     "list with status=open or to=<host>",
			positional: []string{"action", "id"},
		},
		{
			name:  "inbox",
			title: "Files between hosts",
			hints: &Hints{Destructive: true}, // remove, and put with overwrite
			desc: "Send files or folders to another of the user's Claude Code hosts (this is no mail): put them into its inbox on the exchange, list what arrived for this host, or remove an entry once handled. " +
				"Use it when the user wants files moved between the hosts.",
			params: []param{
				enum("action", "what to do", "list", "put", "remove").req(),
				str("to", "put: target host; list: whose inbox (default this host)"),
				strList("paths", "put: absolute local paths of files or folders"),
				str("note", "put: what the files are for"),
				str("name", "remove: entry name as listed"),
				boolean("overwrite", "put: replace entries of the same name"),
			},
			run:        runInbox,
			positional: []string{"action", "name"},
		},
	}
}

// Tools returns the definitions of every tool, in a stable order.
func Tools() []ToolDef {
	defs := make([]ToolDef, 0, len(registry))
	for _, t := range registry {
		defs = append(defs, ToolDef{Name: t.name, Title: t.title, Description: t.desc, InputSchema: t.schema(), Annotations: t.hints})
	}
	return defs
}

// formerPrefix was in front of every tool name before 1.4.0.
const formerPrefix = "exchange_"

// byFormerName finds a tool by the name it had before 1.4.0. A session that
// was open during the update still calls it so; the former names are not
// listed anywhere.
func byFormerName(name string) *tool {
	if short, ok := strings.CutPrefix(name, formerPrefix); ok {
		return lookup(short)
	}
	return nil
}

func lookup(name string) *tool {
	for _, t := range registry {
		if t.name == name {
			return t
		}
	}
	return nil
}

// Call runs the tool name with args (as decoded from JSON). A returned error
// is a message for the caller, cut like the output; it never panics.
func Call(env *core.Env, name string, raw map[string]any) (string, error) {
	t := lookup(name)
	if t == nil {
		t = byFormerName(name)
	}
	if t == nil {
		return "", fmt.Errorf("%w %q; the tools are: %s", ErrUnknownTool, short(name), strings.Join(toolNames(), ", "))
	}
	return call(env, t, raw, fromMCP, t.run)
}

// CallFromTerminal is Call for the command line: the calls that the output
// suggests are written as commands.
func CallFromTerminal(env *core.Env, name string, raw map[string]any) (string, error) {
	t := lookup(name)
	if t == nil {
		return "", fmt.Errorf("%w %q", ErrUnknownTool, short(name))
	}
	return call(env, t, raw, fromTerminal, t.run)
}

// call checks the arguments and calls run for the tool t.
func call(env *core.Env, t *tool, raw map[string]any, from caller, run func(*core.Env, request) (string, error)) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = "", fmt.Errorf("internal error in %s: %s", t.name, short(fmt.Sprint(r)))
		}
		if err != nil {
			err = capError(err, t.narrow)
		}
	}()
	if raw == nil {
		raw = map[string]any{}
	}
	a, err := validateObject(t.name, t.schema(), raw)
	if err != nil {
		return "", err
	}
	if env == nil {
		return "", errors.New("no environment loaded")
	}
	out, err = run(env, request{args(a), from})
	if err != nil {
		return "", plainError(err)
	}
	return capOutput(out, t.narrow), nil
}

func toolNames() []string {
	var n []string
	for _, t := range registry {
		n = append(n, t.name)
	}
	return n
}

// plainError turns a share error into the standard one-line explanation;
// it still matches core.ErrShareUnavailable.
func plainError(err error) error {
	if errors.Is(err, core.ErrShareUnavailable) {
		return &wrapped{msg: fmt.Sprintf("the exchange is not available (%s); its tools cannot work until it is reachable", core.ShareReason(err)), err: err}
	}
	return err
}

// wrapped is an error with its own message that still unwraps to err.
type wrapped struct {
	msg string
	err error
}

func (w *wrapped) Error() string { return w.msg }
func (w *wrapped) Unwrap() error { return w.err }

// capError applies the output limit to an error's text, keeping what it
// wraps.
func capError(err error, narrow string) error {
	msg := err.Error()
	if utf8.RuneCountInString(msg) <= MaxOutput {
		return err
	}
	return &wrapped{msg: strings.TrimRight(capOutput(msg, narrow), "\n"), err: err}
}

// capOutput cuts s to MaxOutput characters at a line break and says how to
// narrow the request.
func capOutput(s, narrow string) string {
	s = strings.TrimRight(s, "\n") + "\n"
	if utf8.RuneCountInString(s) <= MaxOutput {
		return s
	}
	cut, n := 0, 0
	for i := range s {
		if n == MaxOutput-300 {
			cut = i
			break
		}
		n++
	}
	if nl := strings.LastIndexByte(s[:cut], '\n'); nl > 0 {
		cut = nl + 1
	}
	if narrow == "" {
		narrow = "narrow the request"
	}
	return s[:cut] + fmt.Sprintf("[output cut at %d characters; %s]\n", MaxOutput, narrow)
}
