package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const (
	serverLock = ".cx-lock"
	// maxOps is the number of steps in one script.
	maxOps = 500
	// maxBeats is how many signs of life in a row may fail.
	maxBeats = 3
)

// Tests shorten these.
var (
	// lockWait is how long a sync waits for another one on the server.
	lockWait = 30 * time.Second
	// lockBeat is how often a long transfer shows the server a sign of life.
	lockBeat = 2 * time.Minute
	// callLimit ends a command on a server whose disk does not answer. ssh does
	// not notice that. The longest scripts copy one batch.
	callLimit = 20 * time.Minute
	// slowestLine is what a transfer gets on top of that: a second for so many
	// bytes.
	slowestLine int64 = 16 << 10
)

// server speaks with the exchange on the other side. It has no state of its
// own besides how to reach it.
type server struct {
	runner Runner
	target core.Target
	config string // ssh config file, "" for the user's own
	stage  string // name of our staging folder there
	owner  string // "<client> <run>", the owner of our locks
	// joining is true for the first sync of a host, which no other one follows
	// by itself.
	joining bool
}

// next says how a sync that broke goes on.
func (s *server) next() string {
	if s.joining {
		return againTheRun
	}
	return "the next sync goes on"
}

// sshOptions go to every ssh and scp, also to the one that rsync starts.
func (s *server) sshOptions() []string {
	var o []string
	if s.config != "" {
		o = append(o, "-F", s.config)
	}
	return append(o, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4",
		"-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ForwardX11=no")
}

// root is the folder on the server as a shell word that is no option.
func (s *server) root() string {
	if strings.HasPrefix(s.target.Path, "/") {
		return s.target.Path
	}
	return "./" + s.target.Path
}

// value is a variable of a script.
type value struct{ name, text string }

// call runs a script on the server. It returns its answer when the script
// ran to its end.
func (s *server) call(ctx context.Context, body string, vals ...value) (answer, error) {
	id, err := randomID()
	if err != nil {
		return answer{}, err
	}
	mark := "cx-" + id
	var sb strings.Builder
	for _, v := range append([]value{{"M", mark}, {"X", id}, {"R", s.root()}, {"STG", s.stage}, {"O", s.owner}}, vals...) {
		sb.WriteString(v.name + "=" + core.ShellQuote(v.text) + "\n")
	}
	sb.WriteString(library)
	sb.WriteString(body)
	sb.WriteString("\nsay done\n")
	// The language is set before sh starts: dash 0.5.13 puts bytes of its own
	// around the é of a here-document when it started in UTF-8.
	args := append(s.sshOptions(), "-T", "-C", "--", s.target.Login(), "env", "LC_ALL=C", "sh", "-s")
	out, err := s.run(ctx, Command{Name: "ssh", Args: args, Stdin: []byte(sb.String())}, 0)
	if err != nil {
		return answer{}, err
	}
	a := answer{mark: mark}
	_, text, begun := bytes.Cut(out.Stdout, []byte(mark+" begin\n"))
	if !begun {
		if out.Code == 0 || (out.Code > 0 && out.Code != 255 && out.Stderr == "") {
			return a, &Error{Kind: KindServer, Target: s.target, Detail: "server " + s.target.Host + " did not run the command of claude-exchange; its login must allow the program sh"}
		}
		return a, failure(s.target, "ssh", out)
	}
	a.lines, a.stderr = strings.Split(strings.TrimSuffix(string(text), "\n"), "\n"), out.Stderr
	if why, failed := a.find("fail"); failed {
		return a, s.refusal(why, out.Stderr)
	}
	if _, ok := a.find("done"); !ok {
		return a, failure(s.target, "ssh", out)
	}
	return a, nil
}

// run starts a command that moves so many bytes and ends it when it takes far
// too long: the connection of a server whose disk hangs stays alive.
func (s *server) run(ctx context.Context, c Command, bytes int64) (Output, error) {
	limited, cancel := context.WithTimeout(ctx, callLimit+time.Duration(bytes/slowestLine)*time.Second)
	defer cancel()
	out, err := s.runner.Run(limited, c)
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		return out, &Error{Kind: KindUnreachable, Target: s.target, Detail: "a command there did not end; its disk may hang"}
	}
	return out, s.wrap(err)
}

// wrap adds the server to an *Error of the runner.
func (s *server) wrap(err error) error {
	if e := AsError(err); e != nil && e.Target.Host == "" {
		e.Target = s.target
	}
	return err
}

// refusal turns the "fail" line of a script into an error.
func (s *server) refusal(why, stderr string) error {
	e := &Error{Kind: KindServer, Target: s.target}
	word, rest, _ := strings.Cut(why, " ")
	switch word {
	case "nofolder":
		e.Kind, e.Detail = KindNoExchange, "the folder is missing"
	case "nomarker":
		e.Kind, e.Detail = KindNoExchange, "the folder has no "+core.MarkerFile+" file"
	case "layout":
		e.Kind = KindNewerLayout
	case "notempty":
		e.Detail = fmt.Sprintf("%s is not empty and is not an exchange; choose a new folder", s.target)
	case "isfile":
		e.Detail = fmt.Sprintf("%s is a file, not a folder; name a folder for the exchange", s.target)
	case "noparent":
		e.Detail = fmt.Sprintf("the folder above %s does not exist on the server; mount its disk or create it first", s.target)
	case "lost":
		e.Detail = "another computer took over the lock on the server"
	default: // write
		out := failure(s.target, "ssh", Output{Code: 1, Stderr: stderr})
		if out.Kind == KindFull {
			return out
		}
		what := oneLine(rest)
		if rest == s.root() {
			what = s.target.Path
		}
		e.Detail = fmt.Sprintf("cannot write %s on server %s: %s", what, s.target.Host, lastLine(stderr))
		if denied(stderr) {
			if e.Do = writeThere; s.joining {
				e.Do = "give the login on the server the right to write there, then " + againTheRun
			}
		}
	}
	return e
}

// seen is what one look at the server found.
type seen struct {
	Now      int64 // the server's clock
	Free     int64 // bytes, -1 when unknown
	HasRsync bool
	// Open is true when other accounts of the server can write to the
	// exchange or to its programs.
	Open bool
	// Token is the last entry of the change list, "" when there is none.
	Token string
	// Known is true when the change list holds the token that was asked for.
	Known bool
	// SentDone is true when the list holds the word of the last step whose
	// answer did not arrive.
	SentDone bool
	Shared   Listing
	// Odd are the links and other things in the shared areas that are neither
	// a file nor a folder.
	Odd map[string]bool
	// Areas are the latest marks of the shared folders, see markedAreas. With
	// the lock it is the word of this look, or "" when it cannot be written.
	Areas map[string]string
	// Keeps names the shared folders that hold the mark of the last sync.
	Keeps map[string]bool
	// Unsure is set when a folder could not be listed as a whole.
	Unsure string
	// Program are the files of bin/ and skill/.
	Program  Listing
	Versions Program
	Hosts    map[string]Mirror
	// HostsShut is true when the folder of the hosts cannot be read.
	HostsShut bool
	LeftOut   []string
	// Busy names who holds the lock, when it was asked for and not free.
	Busy string
	// Folds is true when the file system there takes two names that differ only
	// in letter case for one.
	Folds bool
	// Holder is the owner of the lock.
	Holder string
	// Left is true when our staging folder is there.
	Left bool
}

const probeBody = `
if [ -n "$W" ]; then
	if take "$L" "$O" "$W"; then
		rm -rf "$STG/out"
		[ -z "$CLEAR" ] || rm -rf "$STG/in"
		mkdir -p "$STG" .cx-tmp || fail write "$STG"
		touch "$STG"
		t=$(now)
		for d in .cx-stage-* .cx-lock*-old-*; do
			[ -e "$d" ] && [ "$d" != "$STG" ] && [ $((t - $(mt "$d"))) -gt 86400 ] && rm -rf "$d"
		done
		find .cx-tmp -type f -mtime +1 -exec rm -f {} \;
		for a in $MARKED; do
			[ -L "$a" ] && continue
			mkdir -p "$a" 2>/dev/null
			add "$a" .cx-area "$X" 2>/dev/null
		done
	else
		say done
		exit 0
	fi
fi
say "now $(now)"
o=; [ -f "$L/owner" ] && IFS= read -r o <"$L/owner"
say "holder $o"
[ ! -e "$STG" ] || say left
[ ! -e .CX-ROOT ] || say folds
say free
df -Pk . 2>/dev/null
say "end 0"
if command -v rsync >/dev/null 2>&1; then say rsync; fi
[ -z "$(find . bin -prune -type d \( -perm -020 -o -perm -002 \) 2>/dev/null)" ] || say open
if [ -f .remote/changes ]; then
	[ -n "$W" ] || say "token $(tail -n 1 .remote/changes)"
	[ -n "$K" ] && grep "^$K\$" .remote/changes >/dev/null 2>&1 && say known
	[ -n "$K2" ] && grep "^$K2\$" .remote/changes >/dev/null 2>&1 && say sentdone
fi
if [ -n "$W" ]; then word "$X"; say "token $X"; fi
for a in $AREAS; do
	if [ -L "$a" ]; then say "link $a"
	elif [ -d "$a" ]; then
		say "area $a"; lst "$a"; say "end $?"
		say "odd $a"; odd "$a"; say "end $?"
		v=; [ -f "$a/.cx-area" ] && v=$(tail -n 1 "$a/.cx-area" 2>/dev/null)
		[ -z "$W" ] || [ "$v" = "$X" ] || v=
		say "mark $a $v"
	elif [ -e "$a" ]; then say "area $a"; say "end 1"; fi
done
for m in $MARKS; do
	a=${m%%=*}
	grep "^${m#*=}\$" "$a/.cx-area" >/dev/null 2>&1 && say "keeps $a"
done
if [ -L exchange.json ]; then say "link exchange.json"
elif [ -f exchange.json ]; then say single; stat $SC "$SF" ./exchange.json; say "end $?"; fi
for a in bin skill; do
	[ -d "$a" ] || continue
	v=
	if [ -f "$a/VERSION" ]; then
		if ( : <"$a/VERSION" ) 2>/dev/null; then IFS= read -r v <"$a/VERSION"; else say "noversion $a"; fi
	fi
	say "version $a $v"
	say "program $a"; lst "$a"; say "end $?"
done
shut hosts && say hostsshut
for d in hosts/*; do
	[ -d "$d" ] || continue
	h=${d#hosts/}
	case $h in *[!a-z0-9-]*) continue ;; esac
	say "host $h"
	shut "$d" && say shut
	v=; [ -f "$d/.mirror-id" ] && IFS= read -r v <"$d/.mirror-id"
	say "id $v"
	if [ -f "$d/host.json" ]; then say json; cat "$d/host.json"; echo; say "end $?"; fi
done
here
`

// look probes the server: one call returns everything a plan needs. With
// lock it first takes the lock of the shared areas and waits up to wait.
// Every look with the lock adds a word to the change list, which becomes the
// token: whatever this side takes over from the server, it can tell later
// whether the server went back to before that.
func (s *server) look(ctx context.Context, st *state, lock bool, wait time.Duration, clear bool) (*seen, error) {
	w, c := "", ""
	if lock {
		w = strconv.Itoa(max(1, int(wait/time.Second)))
	}
	if clear {
		c = "1"
	}
	token, last := "", ""
	var marks []string
	if st != nil {
		token = st.Token
		for _, a := range markedAreas {
			if _, there, ok := strings.Cut(st.Areas[a], " "); ok {
				marks = append(marks, a+"="+there)
			}
		}
		if st.Sent != nil {
			last = st.Sent.Word
		}
	}
	a, err := s.call(ctx, enter+probeBody, value{"W", w}, value{"L", serverLock}, value{"K", token}, value{"K2", last},
		value{"CLEAR", c}, value{"AREAS", strings.Join(sharedAreas, " ")}, value{"MARKED", strings.Join(markedAreas, " ")},
		value{"MARKS", strings.Join(marks, " ")})
	if err != nil {
		return nil, err
	}
	windows := runtime.GOOS == "windows"
	v := &seen{Free: -1, Shared: Listing{}, Odd: map[string]bool{}, Areas: map[string]string{}, Keeps: map[string]bool{}, Program: Listing{}, Hosts: map[string]Mirror{}}
	if who, busy := a.find("busy"); busy {
		v.Busy = who
		if v.Busy == "" {
			v.Busy = "another computer"
		}
		return v, nil
	}
	v.Holder, _ = a.find("holder")
	_, v.Left = a.find("left")
	_, v.Folds = a.find("folds")
	_, v.HasRsync = a.find("rsync")
	_, v.Open = a.find("open")
	_, v.Known = a.find("known")
	_, v.SentDone = a.find("sentdone")
	v.Token, _ = a.find("token")
	if n, ok := a.find("now"); ok {
		v.Now, _ = strconv.ParseInt(n, 10, 64)
	}
	if lines, _, ok := a.block("free"); ok {
		v.Free = freeSpace(lines)
	}
	_, v.HostsShut = a.find("hostsshut")
	list := func(word, prefix string, into Listing) error {
		lines, code, ok := a.block(word)
		if !ok {
			if _, begun := a.find(word); begun {
				return s.cutShort()
			}
			return nil
		}
		bad, err := parseListing(lines, prefix, windows, into)
		if err != nil {
			return &Error{Kind: KindServer, Target: s.target, Detail: err.Error()}
		}
		v.LeftOut = append(v.LeftOut, bad...)
		if code != 0 && v.Unsure == "" {
			v.Unsure = strings.TrimSuffix(prefix, "/")
			if v.Unsure == "" {
				v.Unsure = core.SharedFile
			}
		}
		return nil
	}
	for _, area := range sharedAreas {
		if err := list("area "+area, area+"/", v.Shared); err != nil {
			return nil, err
		}
		lines, _, _ := a.block("odd " + area)
		for _, l := range lines {
			v.Odd[area+"/"+strings.TrimPrefix(l, "./")] = true
		}
		v.Areas[area], _ = a.find("mark " + area)
		_, v.Keeps[area] = a.find("keeps " + area)
	}
	for _, p := range append([]string{core.SharedFile}, sharedAreas...) {
		if _, link := a.find("link " + p); link {
			v.Odd[p] = true
		}
	}
	if err := list("single", "", v.Shared); err != nil {
		return nil, err
	}
	for p := range v.Shared {
		if generated[p] {
			delete(v.Shared, p)
		}
	}
	for _, dir := range []string{"bin", "skill"} {
		if err := list("program "+dir, dir+"/", v.Program); err != nil {
			return nil, err
		}
		// Without its version the program there would count as none.
		if _, shut := a.find("noversion " + dir); shut && v.Unsure == "" {
			v.Unsure = dir
		}
	}
	v.Versions.Bin, _ = a.find("version bin")
	v.Versions.Skill, _ = a.find("version skill")
	v.Versions.Bin, v.Versions.Skill = strings.TrimSpace(v.Versions.Bin), strings.TrimSpace(v.Versions.Skill)

	for i, l := range a.lines {
		t, own := a.mine(l)
		name, isHost := strings.CutPrefix(t, "host ")
		if !own || !isHost || !core.ValidHost(name) {
			continue
		}
		rest := answer{mark: a.mark, lines: a.lines[i+1:]}
		for j, l := range rest.lines {
			if t, own := rest.mine(l); own && strings.HasPrefix(t, "host ") {
				rest.lines = rest.lines[:j]
				break
			}
		}
		m := Mirror{Exists: true}
		_, m.Shut = rest.find("shut")
		id, _ := rest.find("id")
		m.ID, m.Gen = core.ParseMirrorID(id)
		if lines, code, ok := rest.block("json"); ok && code == 0 {
			m.HasInfo = json.Unmarshal([]byte(strings.Join(lines, "\n")), &m.Info) == nil
		} else if _, begun := rest.find("json"); begun {
			m.Shut = true
		}
		v.Hosts[name] = m
	}
	return v, nil
}

// cutShort is the error for an answer that lacks the end of a list. Taken as an
// empty list it would look like deleted files, or like nothing to do.
func (s *server) cutShort() error {
	return &Error{Kind: KindServer, Target: s.target, Detail: "server " + s.target.Host + " sent a list that was cut short; " + s.next()}
}

// freeSpace reads the available bytes from the output of df -Pk: the number
// before the percentage.
func freeSpace(lines []string) int64 {
	for _, l := range slices.Backward(lines) {
		f := strings.Fields(l)
		for i := len(f) - 1; i > 0; i-- {
			if strings.HasSuffix(f[i], "%") {
				if n, err := strconv.ParseInt(f[i-1], 10, 64); err == nil {
					return n * 1024
				}
			}
		}
	}
	return -1
}

// hostSeen is one mirror on the server with its files.
type hostSeen struct {
	Mirror Mirror
	IDLine string // .mirror-id as it was before the files were listed
	JSON   []byte // host.json
	Files  Listing
	Left   []string
	Folds  bool // see seen
	Busy   string
}

const hostBody = `
if [ -n "$W" ]; then
	take "$L" "$O" "$W" || { say done; exit 0; }
	rm -rf "$STG/out"
	[ -z "$CLEAR" ] || rm -rf "$STG/in"
	mkdir -p "$STG" .cx-tmp "hosts/$H" || fail write "hosts/$H"
	touch "$STG"
fi
d=hosts/$H
[ ! -e .CX-ROOT ] || say folds
if [ -d "$d" ]; then
	say exists
	shut "$d" && say shut
	v=; [ -f "$d/.mirror-id" ] && IFS= read -r v <"$d/.mirror-id"
	say "id $v"
	if [ -f "$d/host.json" ]; then say json; cat "$d/host.json"; echo; say "end $?"; fi
	say files; lst "$d"; say "end $?"
fi
here
`

func hostLock(host string) string { return serverLock + "-" + host }

// lookHost lists the files of one host mirror. With lock it first takes the
// lock for writing to it.
func (s *server) lookHost(ctx context.Context, host string, lock, clear bool) (*hostSeen, error) {
	w, c := "", ""
	if lock {
		w = "5"
	}
	if clear {
		c = "1"
	}
	a, err := s.call(ctx, enter+hostBody, value{"H", host}, value{"L", hostLock(host)}, value{"W", w}, value{"CLEAR", c})
	if err != nil {
		return nil, err
	}
	v := &hostSeen{Files: Listing{}}
	if who, busy := a.find("busy"); busy {
		v.Busy = "another computer"
		if who != "" {
			v.Busy = who
		}
		return v, nil
	}
	_, v.Mirror.Exists = a.find("exists")
	_, v.Folds = a.find("folds")
	v.IDLine, _ = a.find("id")
	v.Mirror.ID, v.Mirror.Gen = core.ParseMirrorID(v.IDLine)
	_, v.Mirror.Shut = a.find("shut")
	if lines, code, ok := a.block("json"); ok && code == 0 {
		v.JSON = []byte(strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n")
		v.Mirror.HasInfo = json.Unmarshal(v.JSON, &v.Mirror.Info) == nil
	} else if _, begun := a.find("json"); begun {
		v.Mirror.Shut = true
	}
	if lines, code, ok := a.block("files"); !ok {
		if v.Mirror.Exists {
			return nil, s.cutShort()
		}
	} else {
		if v.Left, err = parseListing(lines, "", runtime.GOOS == "windows", v.Files); err != nil {
			return nil, &Error{Kind: KindServer, Target: s.target, Detail: err.Error()}
		}
		if code != 0 || v.Mirror.Shut {
			e := &Error{Kind: KindServer, Target: s.target, Part: true, Do: readThere,
				Detail: fmt.Sprintf("the folder hosts/%s on server %s, or a file in it, cannot be read, so the host %s was not synced", host, s.target.Host, host)}
			if !v.Mirror.Shut && !denied(a.stderr) {
				e.Do, e.Detail = "", fmt.Sprintf("the folder hosts/%s on server %s changed while it was read, or cannot be read (%s)", host, s.target.Host, lastLine(a.stderr))
			}
			return nil, e
		}
	}
	return v, nil
}

// op is one step of a script that changes the exchange on the server. from
// is what must be at path for the step to happen: nil means nothing may be
// there, anyFile that it does not matter.
type op struct {
	do   string // save, trash, del, aside, put, putx
	path string
	arg  string // the other path: copy, trash folder, aside name, staged file
	from *File
}

var anyFile = &File{Size: -1}

// opDone is the outcome of an op: whether it was done and, for save and put,
// the file as the server has it now.
type opDone struct {
	ok bool
	at File
	// why is what the server said when it could not do the step, "" when another
	// version was there.
	why string
}

const opsBody = `
[ -z "$L" ] || holds "$L" "$O" || fail lost
T='	'
is() { # is PATH SIZE TIME: the file is the one the plan was made from
	case $2 in '*') [ ! -d "$1" ]; return ;; -) [ ! -e "$1" ] && [ ! -L "$1" ]; return ;; esac
	[ -f "$1" ] || return 1
	[ "$2 $3" = "$(stat $SC "$SM" "$1")" ]
}
# step returns 1 when another version is there, 2 when it cannot be done.
step() {
	at=
	case $op in
	save) # a put of the same file is only done when this worked
		bad=$p; at=$a
		is "$p" "$es" "$em" && [ -f "$p" ] || return 1
		parent "$a" && cp -p "$p" ".cx-tmp/$X" && mv -f ".cx-tmp/$X" "$a" && bad= || return 2 ;;
	trash)
		is "$p" "$es" "$em" || return 1
		[ -e "$a" ] && a=$a.$X
		parent "$a" && mv "$p" "$a" && prune "$p" || return 2 ;;
	del)
		[ ! -d "$p" ] || return 1
		rm -f "$p" && prune "$p" || return 2 ;;
	aside)
		[ -e "$a" ] || mv "$p" "$a" || return 2 ;;
	put|putx)
		at=$p
		[ "$p" != "$bad" ] || return 1
		# Folders without a file in them are not listed; they are in the way
		# of a file only here.
		[ ! -d "$p" ] || find "./$p" -depth -type d -exec rmdir {} \; 2>/dev/null
		is "$p" "$es" "$em" || return 1
		[ -f "$STG/in/$a" ] || { echo "$p did not arrive" >&2; return 2; }
		if [ $op = putx ]; then chmod 700 "$STG/in/$a"; else chmod 600 "$STG/in/$a"; fi
		parent "$p" && mv -f "$STG/in/$a" "$p" || return 2 ;;
	*) return 1 ;;
	esac
}
mkdir -p .cx-tmp || fail write .cx-tmp
bad=
left=
n=0
exec 3>&2
while IFS=$T read -r op es em a p; do
	n=$((n + 1))
	step
	c=$?
	if [ $c = 0 ]; then
		if [ -n "$at" ]; then say "ok $n $(stat $SC "$SM" "$at")"; else say "ok $n"; fi
	else
		# The first reason is enough and stays the last message.
		if [ $c = 1 ]; then say "no $n"; else say "cannot $n"; exec 2>/dev/null; fi
		left=-part
		[ -z "$MUST" ] || break
	fi
done <<'CX-END-OF-LIST'
`

// afterOps follows the list. The new entry of the change list is what tells
// every host later whether the server still is where they left it. It says
// when a step was left out.
const afterOps = `CX-END-OF-LIST
exec 2>&3 3>&-
if [ -n "$NEW" ]; then
	word "$NEW$left"
	for a in $TOUCHED; do add "$a" .cx-area "$NEW" 2>/dev/null && say "mark $a"; done
	t=$(now)
	for d in .remote-trash/*; do
		[ -d "$d" ] && [ $((t - $(mt "$d"))) -gt 2592000 ] && rm -rf "$d"
	done
fi
rm -rf "$STG/in"
sync -f . 2>/dev/null || sync
here
`

// apply runs steps on the server and returns what became of them. lock is the
// lock that must still be ours, change a new entry for the change list, which
// gets partWord behind it when a step was not done. It is also the new mark of
// the shared folders that the steps are in; marked are those that took it. With
// must, the first step that fails ends the list.
func (s *server) apply(ctx context.Context, lock string, ops []op, change string, must bool) (done []opDone, marked map[string]bool, err error) {
	var touched []string
	var sb strings.Builder
	sb.WriteString(enter + opsBody)
	for _, o := range ops {
		size, mtime := "-", "-"
		switch {
		case o.from == anyFile:
			size = "*"
		case o.from != nil:
			size, mtime = strconv.FormatInt(o.from.Size, 10), strconv.FormatInt(o.from.Mtime, 10)
		}
		arg := o.arg
		if arg == "" {
			arg = "-"
		}
		fmt.Fprintf(&sb, "%s\t%s\t%s\t%s\t%s\n", o.do, size, mtime, arg, o.path)
		if a := areaOf(o.path); slices.Contains(markedAreas, a) && !slices.Contains(touched, a) {
			touched = append(touched, a)
		}
	}
	sb.WriteString(afterOps)
	m := ""
	if must {
		m = "1"
	}
	a, err := s.call(ctx, sb.String(), value{"L", lock}, value{"NEW", change}, value{"MUST", m},
		value{"TOUCHED", strings.Join(touched, " ")})
	if err != nil {
		return nil, nil, err
	}
	marked = map[string]bool{}
	for _, t := range touched {
		_, marked[t] = a.find("mark " + t)
	}
	done = make([]opDone, len(ops))
	for _, l := range a.lines {
		t, _ := a.mine(l)
		f := strings.Fields(t)
		if len(f) < 2 || (f[0] != "ok" && f[0] != "cannot") {
			continue
		}
		i, err := strconv.Atoi(f[1])
		if err != nil || i < 1 || i > len(done) {
			continue
		}
		if f[0] == "cannot" {
			if done[i-1].why = lastLine(a.stderr); done[i-1].why == "" {
				done[i-1].why = "it gave no reason"
			}
			continue
		}
		d := opDone{ok: true}
		if len(f) == 4 {
			d.at.Size, _ = strconv.ParseInt(f[2], 10, 64)
			d.at.Mtime, _ = strconv.ParseInt(f[3], 10, 64)
		}
		done[i-1] = d
	}
	return done, marked, nil
}

// partWord is what a word of the change list ends with when not every step of
// its script was done.
const partWord = "-part"

func allDone(done []opDone) bool {
	return !slices.ContainsFunc(done, func(d opDone) bool { return !d.ok })
}

// reason is why the server could not do the first step that it could not do, as
// the end of a sentence.
func reason(done []opDone) string {
	for _, d := range done {
		if d.why != "" {
			return ": " + d.why
		}
	}
	return ""
}

const gatherBody = `
rm -rf "$STG/out"
mkdir -p "$STG/out" || fail write "$STG"
touch "$STG"
n=0
while IFS= read -r p; do
	n=$((n + 1))
	[ -f "$p" ] || continue
	if [ -n "$WHOLE" ]; then why=$( { cat <"$p" >/dev/null; } 2>&1 )
	else why=$( { : <"$p"; } 2>&1 ); fi || { say "cannot $n $why"; continue; }
	ln "$p" "$STG/out/$n" 2>/dev/null || cp -p "$p" "$STG/out/$n" || fail write "$STG/out/$n"
done <<'CX-END-OF-LIST'
`

// gather puts files together in <stage>/out under the numbers 1, 2, …, from
// where one scp fetches them. It leaves out those that cannot be read, because
// scp fails with them, and returns why. With whole it reads all of each file,
// which finds a bad place on the disk too.
func (s *server) gather(ctx context.Context, files []string, whole bool) (cannot map[string]string, err error) {
	w := ""
	if whole {
		w = "1"
	}
	a, err := s.call(ctx, enter+gatherBody+strings.Join(files, "\n")+"\nCX-END-OF-LIST\n", value{"WHOLE", w})
	if err != nil {
		return nil, err
	}
	cannot = map[string]string{}
	for _, l := range a.lines {
		t, _ := a.mine(l)
		rest, ok := strings.CutPrefix(t, "cannot ")
		n, why, _ := strings.Cut(rest, " ")
		if i, err := strconv.Atoi(n); ok && err == nil && i >= 1 && i <= len(files) {
			cannot[files[i-1]] = oneLine(why)
		}
	}
	return cannot, nil
}

const finishBody = `
holds "$L" "$O" || fail lost
sync -f . 2>/dev/null || sync
printf '%s' "$J" >".cx-tmp/$X" && mv -f ".cx-tmp/$X" "hosts/$H/host.json" || fail write "hosts/$H/host.json"
printf '%s\n' "$ID" >".cx-tmp/$X" && mv -f ".cx-tmp/$X" "hosts/$H/.mirror-id" || fail write "hosts/$H/.mirror-id"
rm -rf "$STG"
sync -f . 2>/dev/null || sync
drop "$L" "$O"
here
`

// finishHost makes a pushed mirror complete: host.json, then .mirror-id.
func (s *server) finishHost(ctx context.Context, host string, info []byte, idLine string) error {
	_, err := s.call(ctx, enter+finishBody, value{"H", host}, value{"L", hostLock(host)}, value{"J", string(info)}, value{"ID", idLine})
	return err
}

// beat shows a sign of life for a lock; it fails when the lock is not ours
// any more.
func (s *server) beat(ctx context.Context, lock string) error {
	_, err := s.call(ctx, enter+"holds \"$L\" \"$O\" || fail lost\n[ -d \"$STG\" ] && touch \"$STG\"\n", value{"L", lock})
	return err
}

// release gives a lock back and, with tidy, removes the staging folder.
func (s *server) release(ctx context.Context, lock string, tidy bool) error {
	t := ""
	if tidy {
		t = "1"
	}
	_, err := s.call(ctx, enter+`
rm -rf "$STG/out"
[ -z "$TIDY" ] || rm -rf "$STG"
rmdir "$STG" 2>/dev/null
[ -z "$L" ] || drop "$L" "$O"
`,
		value{"L", lock}, value{"TIDY", t})
	return err
}

const sumBody = `
if command -v sha256sum >/dev/null 2>&1; then sum() { sha256sum; }
elif command -v shasum >/dev/null 2>&1; then sum() { shasum -a 256; }
elif command -v openssl >/dev/null 2>&1; then sum() { openssl dgst -sha256 -r; }
elif command -v sha256 >/dev/null 2>&1; then sum() { sha256 -q; }
else say nosum; fi
n=0
while IFS= read -r p; do
	n=$((n + 1))
	[ -f "$p" ] && say "sum $n $(sum <"$p")"
done <<'CX-END-OF-LIST'
`

// sums returns the SHA-256 of files on the server. One that is missing there
// cannot be read; with able false the server has no program for checksums.
func (s *server) sums(ctx context.Context, files []string) (out map[string]string, able bool, err error) {
	out = map[string]string{}
	for part := range slices.Chunk(files, 4*maxOps) {
		a, err := s.call(ctx, enter+sumBody+strings.Join(part, "\n")+"\nCX-END-OF-LIST\n")
		if err != nil {
			return nil, false, err
		}
		if _, none := a.find("nosum"); none {
			return nil, false, nil
		}
		for _, l := range a.lines {
			t, _ := a.mine(l)
			f := strings.Fields(t)
			if len(f) < 3 || f[0] != "sum" || len(f[2]) != 64 {
				continue
			}
			if i, err := strconv.Atoi(f[1]); err == nil && i >= 1 && i <= len(part) {
				out[part[i-1]] = strings.ToLower(f[2])
			}
		}
	}
	return out, true, nil
}

// emptyIn empties the part of our staging folder that takes files.
func (s *server) emptyIn(ctx context.Context) error {
	_, err := s.call(ctx, enter+`
rm -rf "$STG/in"
[ ! -e "$STG/in" ] || fail write "$STG/in"
`)
	return err
}

// listIn lists what arrived there.
func (s *server) listIn(ctx context.Context) (Listing, error) {
	a, err := s.call(ctx, enter+`
mkdir -p "$STG/in" || fail write "$STG/in"
say in; lst "$STG/in"; say "end $?"
`)
	if err != nil {
		return nil, err
	}
	lines, _, ok := a.block("in")
	if !ok {
		return nil, s.cutShort()
	}
	out := Listing{}
	if _, err := parseListing(lines, "", runtime.GOOS == "windows", out); err != nil {
		return nil, &Error{Kind: KindServer, Target: s.target, Detail: err.Error()}
	}
	return out, nil
}

const createBody = `
[ ! -e "$R" ] || [ -d "$R" ] || fail isfile
if [ -d "$R" ]; then
	cd "$R" || fail write "$R"
	if [ ! -f .cx-root ]; then
		for f in * .[!.]* ..?*; do
			case $f in lost+found|'*'|'.[!.]*'|'..?*') continue ;; esac
			fail notempty
		done
	fi
else
	d=${R%/*}
	[ -d "${d:-/}" ] || fail noparent
	mkdir "$R" || fail write "$R"
	cd "$R" || fail write "$R"
fi
if [ -f .cx-root ]; then say joined
else
	# Whoever can write here can put a program there that every host runs.
	chmod 700 . 2>/dev/null
	printf 1 >.cx-root || fail write .cx-root
fi
here
mkdir -p hosts memory tools handoffs inbox || fail write hosts
`

// create makes the folder an exchange. joined is true when it was one.
func (s *server) create(ctx context.Context) (joined bool, err error) {
	a, err := s.call(ctx, createBody)
	if err != nil {
		return false, err
	}
	_, joined = a.find("joined")
	return joined, nil
}
