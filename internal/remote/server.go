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
	// lockWait is how long a sync waits for another one on the server.
	lockWait = 30 * time.Second
	// lockBeat is how often a long transfer shows the server a sign of life.
	lockBeat = 2 * time.Minute
	// callLimit ends a script on a server whose disk does not answer. ssh does
	// not notice that. The longest scripts copy one batch.
	callLimit = 20 * time.Minute
	// maxOps is the number of steps in one script.
	maxOps = 500
)

// server speaks with the exchange on the other side. It has no state of its
// own besides how to reach it.
type server struct {
	runner Runner
	target core.Target
	config string // ssh config file, "" for the user's own
	stage  string // name of our staging folder there
	owner  string // "<client> <run>", the owner of our locks
}

// sshOptions go to every ssh and scp, also to the one that rsync starts.
func (s *server) sshOptions() []string {
	var o []string
	if s.config != "" {
		o = append(o, "-F", s.config)
	}
	return append(o, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4",
		"-o", "ClearAllForwardings=yes")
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
	args := append(s.sshOptions(), "-T", "-C", "--", s.target.Login(), "sh", "-s")
	limited, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	out, err := s.runner.Run(limited, Command{Name: "ssh", Args: args, Stdin: []byte(sb.String())})
	if err != nil {
		if limited.Err() != nil && ctx.Err() == nil {
			return answer{}, &Error{Kind: KindUnreachable, Target: s.target, Detail: "a command there did not end; its disk may hang"}
		}
		return answer{}, s.wrap(err)
	}
	a := answer{mark: mark}
	_, text, begun := bytes.Cut(out.Stdout, []byte(mark+" begin\n"))
	if !begun {
		if out.Code == 0 || (out.Code != 255 && out.Stderr == "") {
			return a, &Error{Kind: KindServer, Target: s.target, Detail: "server " + s.target.Host + " did not run the command of cx; its login must allow the program sh"}
		}
		return a, failure(s.target, "ssh", out)
	}
	a.lines = strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	if why, failed := a.find("fail"); failed {
		return a, s.refusal(why, out.Stderr)
	}
	if _, ok := a.find("done"); !ok {
		return a, failure(s.target, "ssh", out)
	}
	return a, nil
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
	case "noparent":
		e.Detail = fmt.Sprintf("the folder above %s does not exist on the server; mount its disk or create it first", s.target)
	case "lost":
		e.Detail = "another computer took over the lock on the server"
	default: // write
		out := failure(s.target, "ssh", Output{Code: 1, Stderr: stderr})
		if out.Kind == KindFull {
			return out
		}
		e.Detail = fmt.Sprintf("cannot write %s on server %s: %s", oneLine(rest), s.target.Host, oneLine(stderr))
	}
	return e
}

// seen is what one look at the server found.
type seen struct {
	Now      int64 // the server's clock
	Free     int64 // bytes, -1 when unknown
	HasRsync bool
	// Token is the last entry of the change list, "" when there is none.
	Token string
	// Known is true when the change list holds the token that was asked for.
	Known   bool
	Shared  Listing
	Missing map[string]bool
	// Unsure is set when a folder could not be listed as a whole.
	Unsure string
	// Program are the files of bin/ and skill/.
	Program  Listing
	Versions Program
	Hosts    map[string]Mirror
	LeftOut  []string
	// Busy names who holds the lock, when it was asked for and not free.
	Busy string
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
	else
		say done
		exit 0
	fi
fi
say "now $(now)"
o=; [ -f "$L/owner" ] && IFS= read -r o <"$L/owner"
say "holder $o"
[ ! -e "$STG" ] || say left
say free
df -Pk . 2>/dev/null
say "end 0"
if command -v rsync >/dev/null 2>&1; then say rsync; fi
if [ -f .remote/changes ]; then
	say "token $(tail -n 1 .remote/changes)"
	[ -n "$K" ] && grep "^$K\$" .remote/changes >/dev/null 2>&1 && say known
fi
for a in $AREAS; do
	if [ -d "$a" ]; then say "area $a"; lst "$a"; say "end $?"
	elif [ -e "$a" ] || [ -L "$a" ]; then say "area $a"; say "end 1"
	else say "missing $a"; fi
done
if [ -f exchange.json ]; then say single; stat $SC "$SF" ./exchange.json; say "end $?"; fi
for a in bin skill; do
	[ -d "$a" ] || continue
	v=; [ -f "$a/VERSION" ] && IFS= read -r v <"$a/VERSION"
	say "version $a $v"
	say "program $a"; lst "$a"; say "end $?"
done
for d in hosts/*; do
	[ -d "$d" ] || continue
	h=${d#hosts/}
	case $h in *[!a-z0-9-]*) continue ;; esac
	say "host $h"
	v=; [ -f "$d/.mirror-id" ] && IFS= read -r v <"$d/.mirror-id"
	say "id $v"
	if [ -f "$d/host.json" ]; then say json; cat "$d/host.json"; echo; say "end $?"; fi
done
here
`

// look probes the server: one call returns everything a plan needs. With
// lock it first takes the lock of the shared areas and waits up to wait.
func (s *server) look(ctx context.Context, token string, lock bool, wait time.Duration, clear bool) (*seen, error) {
	w, c := "", ""
	if lock {
		w = strconv.Itoa(max(1, int(wait/time.Second)))
	}
	if clear {
		c = "1"
	}
	a, err := s.call(ctx, enter+probeBody, value{"W", w}, value{"L", serverLock}, value{"K", token},
		value{"CLEAR", c}, value{"AREAS", strings.Join(sharedAreas, " ")})
	if err != nil {
		return nil, err
	}
	windows := runtime.GOOS == "windows"
	v := &seen{Free: -1, Shared: Listing{}, Missing: map[string]bool{}, Program: Listing{}, Hosts: map[string]Mirror{}}
	if who, busy := a.find("busy"); busy {
		v.Busy = who
		if v.Busy == "" {
			v.Busy = "another computer"
		}
		return v, nil
	}
	v.Holder, _ = a.find("holder")
	_, v.Left = a.find("left")
	_, v.HasRsync = a.find("rsync")
	_, v.Known = a.find("known")
	v.Token, _ = a.find("token")
	if n, ok := a.find("now"); ok {
		v.Now, _ = strconv.ParseInt(n, 10, 64)
	}
	if lines, _, ok := a.block("free"); ok {
		v.Free = freeSpace(lines)
	}
	list := func(word, prefix string, into Listing) error {
		lines, code, ok := a.block(word)
		if !ok {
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
		if _, missing := a.find("missing " + area); missing {
			v.Missing[area] = true
			continue
		}
		if err := list("area "+area, area+"/", v.Shared); err != nil {
			return nil, err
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
		id, _ := rest.find("id")
		m.ID, m.Gen = parseMirrorID(id)
		if lines, code, ok := rest.block("json"); ok && code == 0 {
			m.HasInfo = json.Unmarshal([]byte(strings.Join(lines, "\n")), &m.Info) == nil
		}
		v.Hosts[name] = m
	}
	return v, nil
}

// parseMirrorID reads "<id> <generation>" (DESIGN §3).
func parseMirrorID(s string) (string, int64) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return "", 0
	}
	var gen int64
	if len(f) > 1 {
		gen, _ = strconv.ParseInt(f[1], 10, 64)
	}
	return f[0], gen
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
if [ -d "$d" ]; then
	say exists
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
	v.IDLine, _ = a.find("id")
	v.Mirror.ID, v.Mirror.Gen = parseMirrorID(v.IDLine)
	if lines, code, ok := a.block("json"); ok && code == 0 {
		v.JSON = []byte(strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n")
		v.Mirror.HasInfo = json.Unmarshal(v.JSON, &v.Mirror.Info) == nil
	}
	if lines, code, ok := a.block("files"); ok {
		if v.Left, err = parseListing(lines, "", runtime.GOOS == "windows", v.Files); err != nil {
			return nil, &Error{Kind: KindServer, Target: s.target, Detail: err.Error()}
		}
		if code != 0 {
			return nil, &Error{Kind: KindServer, Target: s.target,
				Detail: fmt.Sprintf("the folder hosts/%s on server %s changed while it was read, or cannot be read", host, s.target.Host)}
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

const opsBody = `
[ -z "$L" ] || holds "$L" "$O" || fail lost
T='	'
is() { # is PATH SIZE TIME: the file is the one the plan was made from
	case $2 in '*') [ ! -d "$1" ]; return ;; -) [ ! -e "$1" ] && [ ! -L "$1" ]; return ;; esac
	[ -f "$1" ] || return 1
	set -- "$2" "$3" $(stat $SC "$SM" "$1")
	[ "$1" = "$3" ] || return 1
	[ $(($2 - $4)) -le 2 ] && [ $(($4 - $2)) -le 2 ]
}
step() {
	case $op in
	save) # a put of the same file is only done when this worked
		bad=$p
		is "$p" "$es" "$em" && [ -f "$p" ] || return 1
		parent "$a" && cp -p "$p" ".cx-tmp/$X" && mv -f ".cx-tmp/$X" "$a" && bad= ;;
	trash)
		is "$p" "$es" "$em" || return 1
		[ -e "$a" ] && a=$a.$X
		parent "$a" && mv "$p" "$a" && prune "$p" ;;
	del)
		[ ! -d "$p" ] && rm -f "$p" && prune "$p" ;;
	aside)
		[ -e "$a" ] || mv "$p" "$a" ;;
	put|putx)
		[ "$p" != "$bad" ] || return 1
		is "$p" "$es" "$em" && [ -f "$STG/in/$a" ] || return 1
		if [ $op = putx ]; then chmod 700 "$STG/in/$a"; else chmod 600 "$STG/in/$a"; fi
		parent "$p" && mv -f "$STG/in/$a" "$p" ;;
	*) return 1 ;;
	esac
}
mkdir -p .cx-tmp || fail write .cx-tmp
bad=
n=0
while IFS=$T read -r op es em a p; do
	n=$((n + 1))
	if step; then say "ok $n"
	else
		say "no $n"
		[ -z "$MUST" ] || break
	fi
done <<'CX-END-OF-LIST'
`

// afterOps follows the list. The new entry of the change list is what tells
// every host later whether the server still is where they left it.
const afterOps = `CX-END-OF-LIST
if [ -n "$NEW" ]; then
	mkdir -p .remote || fail write .remote
	printf '%s\n' "$NEW" >>.remote/changes || fail write .remote/changes
	if [ "$(wc -l <.remote/changes)" -gt 5000 ]; then
		tail -n 4000 .remote/changes >".remote/.cx-$X" && mv -f ".remote/.cx-$X" .remote/changes
	fi
	t=$(now)
	for d in .remote-trash/*; do
		[ -d "$d" ] && [ $((t - $(mt "$d"))) -gt 2592000 ] && rm -rf "$d"
	done
fi
rm -rf "$STG/in"
sync -f . 2>/dev/null || sync
here
`

// apply runs steps on the server and returns which of them were done. lock
// is the lock that must still be ours, change a new entry for the change
// list. With must, the first step that fails ends the list.
func (s *server) apply(ctx context.Context, lock string, ops []op, change string, must bool) ([]bool, error) {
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
	}
	sb.WriteString(afterOps)
	m := ""
	if must {
		m = "1"
	}
	a, err := s.call(ctx, sb.String(), value{"L", lock}, value{"NEW", change}, value{"MUST", m})
	if err != nil {
		return nil, err
	}
	done := make([]bool, len(ops))
	for _, l := range a.lines {
		t, _ := a.mine(l)
		if n, ok := strings.CutPrefix(t, "ok "); ok {
			if i, err := strconv.Atoi(n); err == nil && i >= 1 && i <= len(done) {
				done[i-1] = true
			}
		}
	}
	return done, nil
}

const gatherBody = `
rm -rf "$STG/out"
mkdir -p "$STG/out" || fail write "$STG"
touch "$STG"
n=0
while IFS= read -r p; do
	n=$((n + 1))
	[ -f "$p" ] || continue
	ln "$p" "$STG/out/$n" 2>/dev/null || cp -p "$p" "$STG/out/$n" || fail write "$STG/out/$n"
done <<'CX-END-OF-LIST'
`

// gather puts files together in <stage>/out under the numbers 1, 2, …, from
// where one scp fetches them.
func (s *server) gather(ctx context.Context, files []string) error {
	_, err := s.call(ctx, enter+gatherBody+strings.Join(files, "\n")+"\nCX-END-OF-LIST\n")
	return err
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
else sum() { return 1; }; fi
n=0
while IFS= read -r p; do
	n=$((n + 1))
	[ -f "$p" ] && say "sum $n $(sum <"$p")"
done <<'CX-END-OF-LIST'
`

// sums returns the SHA-256 of files on the server, as far as it can tell.
func (s *server) sums(ctx context.Context, files []string) (map[string]string, error) {
	out := map[string]string{}
	for part := range slices.Chunk(files, 4*maxOps) {
		a, err := s.call(ctx, enter+sumBody+strings.Join(part, "\n")+"\nCX-END-OF-LIST\n")
		if err != nil {
			return nil, err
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
	return out, nil
}

const createBody = `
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
else printf 1 >.cx-root || fail write .cx-root; fi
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
