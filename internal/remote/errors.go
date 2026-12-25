package remote

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Kind says what is wrong with the server.
type Kind string

const (
	KindUnreachable Kind = "unreachable"  // no connection
	KindKeyRefused  Kind = "key_refused"  // the server wants another key
	KindHostKey     Kind = "host_key"     // the server's own key is unknown or changed
	KindNoExchange  Kind = "no_exchange"  // the folder is missing or has no marker
	KindNewerLayout Kind = "newer_layout" // made by a newer claude-exchange
	KindNoClient    Kind = "no_client"    // ssh, scp or rsync is missing here
	KindMethod      Kind = "method"       // the chosen method does not work
	KindFull        Kind = "full"         // no space, on either side
	KindServer      Kind = "server"       // the server answered with a failure
	KindConfig      Kind = "config"       // the address in the config is wrong
	KindBusy        Kind = "busy"         // another computer had the lock there
)

// Error is a problem with the server.
type Error struct {
	Kind   Kind
	Detail string // what the program or the server said, one line
	Target core.Target
}

// Error is one sentence: what is wrong.
func (e *Error) Error() string {
	name := e.Target.Host
	detail := ""
	if e.Detail != "" {
		detail = " (" + e.Detail + ")"
	}
	switch e.Kind {
	case KindUnreachable:
		return "server " + name + " not reachable" + detail
	case KindKeyRefused:
		return "server " + name + " refused the login" + detail
	case KindHostKey:
		if strings.Contains(e.Detail, "CHANGED") {
			return "the key of server " + name + " has changed since the last connection"
		}
		return "server " + name + " is not known to ssh on this host yet"
	case KindNoExchange:
		return fmt.Sprintf("there is no exchange in %s%s", e.Target, detail)
	case KindNewerLayout:
		return fmt.Sprintf("the exchange in %s was made by a newer claude-exchange", e.Target)
	}
	return e.Detail
}

// Fix is what the user can do about it, "" when there is nothing to say.
func (e *Error) Fix() string {
	login := e.Target.Login()
	switch e.Kind {
	case KindKeyRefused:
		return "claude-exchange cannot type a password or a passphrase: set up a key that works without a question, or load it into ssh-agent; test it with: ssh -o BatchMode=yes " + login + " true"
	case KindHostKey:
		if strings.Contains(e.Detail, "CHANGED") {
			return "find out why; after a new installation of the server, remove the old key and connect once by hand: ssh " + login
		}
		return "connect once by hand and check the key it shows: ssh " + login
	case KindNoExchange:
		return fmt.Sprintf("if its disk is not mounted, mount it; to create an exchange there: claude-exchange init --remote %q", e.Target.String())
	case KindNewerLayout:
		return "update claude-exchange on this host"
	case KindMethod:
		return "run claude-exchange install --method auto, which takes scp where rsync does not work"
	case KindNoClient:
		return "install the OpenSSH client"
	}
	return ""
}

// AsError returns the *Error in err, or nil.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return nil
}

// failure turns a failed ssh, scp or rsync into an *Error.
func failure(t core.Target, name string, out Output) *Error {
	e := &Error{Kind: KindServer, Target: t}
	text := out.Stderr
	line := lastLine(text)
	if name == "rsync" {
		// rsync says what is wrong at the start, before a summary. That a file
		// is gone matters less than anything else.
		var said []string
		for _, l := range strings.Split(text, "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "rsync") && (len(said) == 0 || !strings.HasPrefix(l, "rsync error:")) {
				said = append(said, l)
			}
		}
		if i := slices.IndexFunc(said, func(l string) bool { return !isGone(l) }); i >= 0 {
			line = oneLine(said[i])
		} else if len(said) > 0 {
			line = oneLine(said[0])
		}
	}
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("REMOTE HOST IDENTIFICATION HAS CHANGED"):
		e.Kind, e.Detail = KindHostKey, "CHANGED"
	case has("Host key verification failed"):
		e.Kind = KindHostKey
	case strings.Contains(strings.ReplaceAll(text, "Permission denied (13)", ""), "Permission denied ("), // with (13), rsync means a file
		has("Too many authentication failures"):
		e.Kind, e.Detail = KindKeyRefused, line
	case has("No space left on device", "Disk quota exceeded"):
		e.Kind, e.Detail = KindFull, "there is no space left for the transfer"
	case has("Could not resolve", "timed out", "Connection refused", "No route to host",
		"Network is unreachable", "Connection reset", "Connection closed", "Broken pipe",
		"Operation timed out", "not responding", "lost connection", "Name or service not known"),
		name == "ssh" && out.Code == 255:
		e.Kind, e.Detail = KindUnreachable, line
	case out.Code < 0:
		e.Detail = fmt.Sprintf("%s to server %s was ended by another program or the system", name, t.Host)
	default:
		if line == "" {
			line = fmt.Sprintf("exit code %d", out.Code)
		}
		e.Detail = fmt.Sprintf("%s to server %s failed: %s", name, t.Host, line)
	}
	return e
}

// isGone reports whether a message of rsync says that a file is not there any
// more.
func isGone(line string) bool {
	return strings.Contains(line, "rsync warning: some files vanished") ||
		(strings.Contains(line, " link_stat ") && strings.Contains(line, "No such file or directory (2)"))
}

// lastLine is the last line of the messages of a command that says something.
// ssh, scp and a shell say what is wrong at the end, after the banner of the
// server.
func lastLine(text string) string {
	line := ""
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "@@@") || strings.HasPrefix(strings.ToLower(l), "warning:") || strings.HasPrefix(l, "** ") {
			continue
		}
		line = l
	}
	return oneLine(line)
}

// oneLine shortens a message to one printable line.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)), " ")
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "") + "…"
	}
	return s
}
