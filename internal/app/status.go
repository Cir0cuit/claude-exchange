package app

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/install"
	"github.com/Cir0cuit/claude-exchange/internal/items"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
	"github.com/Cir0cuit/claude-exchange/internal/remote"
)

// lowSpace is the free space below which status warns.
const lowSpace = 1 << 30

// staleSync is the age after which this host's mirror counts as old.
const staleSync = 24 * time.Hour

// whatIsCopied is where the lists of DESIGN §3 are for the reader of status.
const whatIsCopied = "What is copied and what never is: https://github.com/Cir0cuit/claude-exchange/blob/main/docs/PRIVACY.md"

func runStatus(env *core.Env, a request) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "This host: %s (claude-exchange %s).\n", env.Host, core.Version)
	if err := env.RequireShare(); err != nil {
		if s := remote.Summary(env); s != "" {
			b.WriteString(s + "\n")
		}
		fmt.Fprintf(&b, "Exchange not available (%s); the claude-exchange tools will not work until it is reachable. Run claude-exchange doctor for details.\n", core.ShareReason(err))
		return b.String(), nil
	}

	fmt.Fprintf(&b, "Exchange: %s", env.ShareRoot)
	if free, err := core.DiskFree(env.ShareRoot); err == nil {
		fmt.Fprintf(&b, ", %s free", core.HumanSize(int64(free)))
		if free < lowSpace {
			b.WriteString(" (LOW: under 1 GB; syncs and inbox copies may fail, ask the user to free space)")
		}
	}
	if err := env.ShareWritable(); err != nil {
		fmt.Fprintf(&b, ", NOT WRITABLE (%s)", core.ShareReason(err))
	}
	b.WriteString(".\n")
	writeServer(&b, env)
	if s := mirror.Problem(env); s != "" {
		b.WriteString("PROBLEM: " + s + "\n")
	}
	if s := mirror.FileProblem(env); s != "" {
		b.WriteString("PROBLEM: " + s + "\n")
	}

	writeHosts(&b, env, a.from)
	writePending(&b, env)
	writeHandoffs(&b, env, a.from)
	writeInbox(&b, env, a.from)

	mems, _ := bank.Memories(env)
	tools, _ := bank.Tools(env, "")
	fmt.Fprintf(&b, "Shared: %s, %s.\n", plural(len(mems), "note", "notes"), plural(len(tools), "tool", "tools"))

	shareVer := "none"
	if data, err := core.ReadFile(env.SharePath("bin", "VERSION")); err == nil && strings.TrimSpace(string(data)) != "" {
		shareVer = strings.TrimSpace(string(data))
	}
	fmt.Fprintf(&b, "Versions: running claude-exchange %s; the exchange holds %s", core.Version, shareVer)
	if install.ShareHasFormerNames(env) {
		b.WriteString(" (an earlier version with other names, which this host does not take by itself; claude-exchange doctor says how)")
	} else if shareVer != "none" && shareVer != core.Version && !install.HasProgram(env) {
		fmt.Fprintf(&b, " (without a program for %s/%s, so this host does not update)", runtime.GOOS, runtime.GOARCH)
	} else if shareVer != "none" && shareVer != core.Version && !env.Config.UpdatesItself() {
		b.WriteString(" (self_update is off, so this host stays as it is)")
	} else if shareVer != "none" && shareVer != core.Version {
		b.WriteString(" (the local copy updates itself at the next session start or sync)")
	}
	b.WriteString(".\n")
	if text, _ := install.PackageStatus(env); text != "" {
		b.WriteString("Package on this computer: " + text + ".\n")
	}
	b.WriteString(whatIsCopied + "\n")
	shared := env.Shared()
	if len(shared.Skip) > 0 {
		fmt.Fprintf(&b, "Not copied, from exchange.json: %s.\n", strings.Join(shared.Skip, ", "))
	}
	if shared.Problem != "" {
		fmt.Fprintf(&b, "%s %s; fix the file.\n", env.SharePath(core.SharedFile), shared.Problem)
	}
	if s := mirror.ReadLeftOut(env.StateDir).Summary(); s != "" {
		fmt.Fprintf(&b, "Left out of the scratch archive at the last sync: %s. List: %s\n", s, env.SharePath("hosts", env.Host, "state", "scratch-left-out.json"))
	}
	return b.String(), nil
}

// writeServer describes the server of this host, as the last sync left it.
func writeServer(b *strings.Builder, env *core.Env) {
	sum := remote.Summary(env)
	if sum == "" {
		return
	}
	b.WriteString(sum + "\n")
	if env.IsLocalCopy() {
		b.WriteString("The exchange above is this host's local copy; each sync brings it and the server together.\n")
	}
	s, _ := remote.ReadStatus(env)
	for i, c := range s.Conflicts {
		if i == 10 {
			fmt.Fprintf(b, "- … %d more\n", len(s.Conflicts)-i)
			break
		}
		fmt.Fprintf(b, "- changed on two hosts: %s; the other version: %s\n", remote.ConflictOf(c), env.SharePath(filepath.FromSlash(c)))
	}
	for _, n := range s.Notes {
		b.WriteString("- " + n + "\n")
	}
}

func writeHosts(b *strings.Builder, env *core.Env, from caller) {
	hosts, err := env.Hosts()
	if err != nil {
		fmt.Fprintf(b, "Hosts: cannot be listed (%v).\n", err)
		return
	}
	now := env.Now()
	b.WriteString("Hosts:\n")
	self, failed := false, mirror.Problem(env) != ""
	for _, h := range hosts {
		label := h.Host
		if h.Host == env.Host {
			label += " (this host)"
			self = true
		}
		var desc []string
		if h.OSPretty != "" {
			desc = append(desc, h.OSPretty)
		} else if h.OS != "" {
			desc = append(desc, h.OS)
		}
		if h.User != "" {
			desc = append(desc, "user "+h.User)
		}
		if len(desc) > 0 {
			label += " [" + strings.Join(desc, ", ") + "]"
		}
		fmt.Fprintf(b, "- %s: last sync %s", label, when(now, h.LastSync))
		if !h.LastChange.IsZero() {
			fmt.Fprintf(b, ", last change %s", core.FormatTime(h.LastChange))
		}
		if h.CxVersion != "" {
			fmt.Fprintf(b, ", claude-exchange %s", h.CxVersion)
		}
		if h.Host == env.Host && failed {
			b.WriteString(" — not written by this host now, see PROBLEM")
		} else if h.Host == env.Host && (h.LastSync.IsZero() || now.Sub(h.LastSync) > staleSync) {
			b.WriteString(" — mirror is old; run " + from.tool("sync"))
		}
		b.WriteString("\n")
	}
	if !self {
		fmt.Fprintf(b, "- %s (this host): not mirrored yet; run %s\n", env.Host, from.tool("sync"))
	}
}

func when(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return fmt.Sprintf("%s (%s)", core.FormatTime(t), core.FormatAge(now, t))
}

func writePending(b *strings.Builder, env *core.Env) {
	sum, err := items.Pending(env)
	if err != nil {
		fmt.Fprintf(b, "To review: cannot be computed (%v).\n", plainError(err))
		return
	}
	b.WriteString(reviewLine(sum) + "\n")
}

// reviewLine is the status line about the differences from other hosts:
// "To review: 3 (2 CLAUDE.md rules, 1 setting; from fedora, windows). For
// information: 7. Hidden: 38. Review with /claude-exchange."
func reviewLine(sum items.Summary) string {
	line := "To review: nothing."
	if sum.Total > 0 {
		line = fmt.Sprintf("To review: %d (%s; from %s).", sum.Total, sum.KindCounts(), strings.Join(sum.Hosts, ", "))
	}
	if sum.Later > 0 {
		line += fmt.Sprintf(" Left for later: %d.", sum.Later)
	}
	if sum.Info > 0 {
		line += fmt.Sprintf(" For information: %d.", sum.Info)
	}
	if sum.Hidden > 0 {
		line += fmt.Sprintf(" Hidden: %d.", sum.Hidden)
	}
	if sum.Total > 0 || sum.Later > 0 {
		line += " Review with /claude-exchange."
	}
	return line
}

func writeHandoffs(b *strings.Builder, env *core.Env, from caller) {
	list, err := bank.HandoffList(env, bank.StatusOpen, env.Host)
	if err != nil {
		fmt.Fprintf(b, "Open handoffs: cannot be listed (%v).\n", err)
		return
	}
	var mine []bank.Handoff
	for _, h := range list {
		if h.From != env.Host {
			mine = append(mine, h)
		}
	}
	if len(mine) == 0 {
		b.WriteString("Open handoffs for this host: none.\n")
		return
	}
	fmt.Fprintf(b, "Open handoffs for this host (%d; read with %s):\n", len(mine), from.call("handoff", "action", "show", "id", "<id>"))
	for i, h := range mine {
		if i == 5 {
			fmt.Fprintf(b, "- … %d more (%s)\n", len(mine)-5, from.call("handoff", "action", "list"))
			break
		}
		fmt.Fprintf(b, "- %s: %s (from %s)\n", h.ID, h.Title, h.From)
	}
}

func writeInbox(b *strings.Builder, env *core.Env, from caller) {
	entries, err := bank.InboxList(env, "")
	if err != nil {
		fmt.Fprintf(b, "Inbox: cannot be listed (%v).\n", err)
		return
	}
	if len(entries) == 0 {
		b.WriteString("Inbox: empty.\n")
		return
	}
	fmt.Fprintf(b, "Inbox: %s waiting (%s).\n", plural(len(entries), "entry", "entries"), from.call("inbox", "action", "list"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// errorReport keeps the head of a sync report with errors: the summary line
// and the first details, which name what to fix first.
func errorReport(report string) string {
	const keep = 21
	lines := strings.Split(strings.TrimRight(report, "\n"), "\n")
	if len(lines) <= keep+1 {
		return report
	}
	return strings.Join(lines[:keep], "\n") + fmt.Sprintf("\n- … and %d more lines; fix the first errors and sync again\n", len(lines)-keep)
}
