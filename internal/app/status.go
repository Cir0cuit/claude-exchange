package app

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/bank"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/install"
	"github.com/Cir0cuit/claude-exchange/internal/items"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// lowSpace is the free space below which status warns.
const lowSpace = 1 << 30

// staleSync is the age after which this host's mirror counts as old.
const staleSync = 24 * time.Hour

// mirrorExclusions summarises DESIGN §3 for the status output.
const mirrorExclusions = "Not mirrored: credentials, caches, session/telemetry/daemon state, plugin caches (only the plugin lists), *.lock *.key *.tmp *.sock files, node_modules/__pycache__/.git folders; from scratch folders: build, cache and environment folders, compiled files, files over 2 MB, and what is over the limit of 32 MB per session; .claude.json is reduced to MCP servers, usage counts and per-project tool settings."

func runStatus(env *core.Env, _ args) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "This host: %s (cx %s).\n", env.Host, core.Version)
	if err := env.RequireShare(); err != nil {
		fmt.Fprintf(&b, "Exchange not available (%s); exchange tools will not work until it is reachable. Run cx doctor for details.\n", core.ShareReason(err))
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

	writeHosts(&b, env)
	writePending(&b, env)
	writeHandoffs(&b, env)
	writeInbox(&b, env)

	mems, _ := bank.Memories(env)
	tools, _ := bank.Tools(env, "")
	fmt.Fprintf(&b, "Shared bank: %s, %s.\n", plural(len(mems), "memory", "memories"), plural(len(tools), "tool", "tools"))

	shareVer := "none"
	if data, err := os.ReadFile(env.SharePath("bin", "VERSION")); err == nil && strings.TrimSpace(string(data)) != "" {
		shareVer = strings.TrimSpace(string(data))
	}
	fmt.Fprintf(&b, "Versions: running cx %s; the exchange holds %s", core.Version, shareVer)
	if shareVer != "none" && shareVer != core.Version && !install.HasProgram(env) {
		fmt.Fprintf(&b, " (without a program for %s/%s, so this host does not update)", runtime.GOOS, runtime.GOARCH)
	} else if shareVer != "none" && shareVer != core.Version {
		b.WriteString(" (the local copy updates itself at the next session start or sync)")
	}
	b.WriteString(".\n")
	b.WriteString(mirrorExclusions + "\n")
	shared := env.Shared()
	if len(shared.Skip) > 0 {
		fmt.Fprintf(&b, "Also not mirrored, from exchange.json: %s.\n", strings.Join(shared.Skip, ", "))
	}
	if shared.Problem != "" {
		fmt.Fprintf(&b, "%s %s; fix the file.\n", env.SharePath(core.SharedFile), shared.Problem)
	}
	if s := mirror.ReadLeftOut(env.StateDir).Summary(); s != "" {
		fmt.Fprintf(&b, "Left out of the scratch archive at the last sync: %s. List: %s\n", s, env.SharePath("hosts", env.Host, "state", "scratch-left-out.json"))
	}
	return b.String(), nil
}

func writeHosts(b *strings.Builder, env *core.Env) {
	hosts, err := env.Hosts()
	if err != nil {
		fmt.Fprintf(b, "Hosts: cannot be listed (%v).\n", err)
		return
	}
	now := env.Now()
	b.WriteString("Hosts:\n")
	self := false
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
			fmt.Fprintf(b, ", cx %s", h.CxVersion)
		}
		if h.Host == env.Host && (h.LastSync.IsZero() || now.Sub(h.LastSync) > staleSync) {
			b.WriteString(" — mirror is old; run exchange_sync")
		}
		b.WriteString("\n")
	}
	if !self {
		fmt.Fprintf(b, "- %s (this host): not mirrored yet; run exchange_sync\n", env.Host)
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
// information: 7. Hidden: 38. Review with /exchange."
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
		line += " Review with /exchange."
	}
	return line
}

func writeHandoffs(b *strings.Builder, env *core.Env) {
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
	fmt.Fprintf(b, "Open handoffs for this host (%d; read with exchange_handoff action=show id=<id>):\n", len(mine))
	for i, h := range mine {
		if i == 5 {
			fmt.Fprintf(b, "- … %d more (exchange_handoff action=list)\n", len(mine)-5)
			break
		}
		fmt.Fprintf(b, "- %s: %s (from %s)\n", h.ID, h.Title, h.From)
	}
}

func writeInbox(b *strings.Builder, env *core.Env) {
	entries, err := bank.InboxList(env, "")
	if err != nil {
		fmt.Fprintf(b, "Inbox: cannot be listed (%v).\n", err)
		return
	}
	if len(entries) == 0 {
		b.WriteString("Inbox: empty.\n")
		return
	}
	fmt.Fprintf(b, "Inbox: %s waiting (exchange_inbox action=list).\n", plural(len(entries), "entry", "entries"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func runSync(env *core.Env, a args) (string, error) {
	if err := env.RequireShare(); err != nil {
		return "", err
	}
	rep, err := mirror.Run(env, mirror.Options{Verify: a.flag("verify")})
	if errors.Is(err, mirror.ErrBusy) {
		return "Another sync is already running; it brings the mirror up to date.\n", nil
	}
	if err != nil {
		return "", fmt.Errorf("sync failed: %w", plainError(err))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Synced %s to the exchange in %s: %d copied, %d appended, %d deleted, %d unchanged, %d skipped, %d errors (%s written).\n",
		env.Host, rep.Duration.Round(time.Millisecond), rep.Copied, rep.Appended, rep.Deleted, rep.Unchanged, rep.Skipped, rep.Errors, core.HumanSize(rep.Bytes))
	for _, d := range rep.Details {
		b.WriteString("- " + d + "\n")
	}
	if s := rep.LeftOut.Summary(); s != "" {
		fmt.Fprintf(&b, "Left out of the scratch archive: %s.\n", s)
	}
	updated, err := install.SelfUpdate(env)
	if updated.Binary {
		b.WriteString("Updated the local cx binary from the exchange; new sessions use it.\n")
	}
	if updated.Skill {
		b.WriteString("Refreshed the /exchange skill from the exchange; new sessions use it.\n")
	}
	if err != nil {
		fmt.Fprintf(&b, "Self-update from the exchange failed: %v\n", err)
	}
	// Fill the skill hash cache now, in the background sync, so the next
	// session start finds it warm.
	_, _ = items.Pending(env)
	if rep.Errors > 0 {
		return "", errors.New(strings.TrimRight(errorReport(b.String()), "\n"))
	}
	return b.String(), nil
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
