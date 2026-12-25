package remote

import (
	"fmt"
	"strconv"
	"strings"
)

// The server runs plain sh scripts that arrive on the stdin of "sh -s", so
// neither the login shell nor its quoting matters. They use only what busybox
// has. Every value goes in as a single-quoted assignment or as a line of a
// quoted here-document. Every line of the answer that is ours starts with a
// random mark, so what a login script prints is ignored.

// library is the start of every script. It ends in the exchange's folder.
const library = `
LC_ALL=C; export LC_ALL
unset CDPATH
umask 077
say() { printf '%s\n' "$M $*"; }
fail() {
	# Not every shell says why a file could not be written.
	if [ "$1" = write ] && [ -f .cx-root ]; then
		case $(df -Pk . 2>/dev/null) in *" 0 100% "*) echo "No space left on device" >&2 ;; esac
	fi
	say "fail $*"
	exit 3
}
say begin
if stat -c %s / >/dev/null 2>&1; then
	SC=-c; SF='%s %Y %a %n'; SM='%s %Y'; ST=%Y
else
	SC=-f; SF='%z %m %Lp %N'; SM='%z %m'; ST=%m
fi
if find / -prune -exec true {} + >/dev/null 2>&1; then EP=+; else EP=';'; fi
NL='
'
here() {
	[ -f .cx-root ] || fail nomarker
	v=; IFS= read -r v <.cx-root
	case $v in ''|1) ;; *) fail layout "$v" ;; esac
}
now() { date +%s; }
mt() { stat $SC "$ST" "$1" 2>/dev/null || echo 0; }

# lst FOLDER: the regular files below it as "size time mode ./path".
lst() {
	( cd "./$1" || exit 1
	find . \( -name '.cx-*' -o -name '.*.tmp' -o -name "*$NL*" \) -prune -o -type f -exec stat $SC "$SF" {} $EP )
}

# shut FOLDER: it is there, but it, or what says whose mirror it is, cannot be
# read.
shut() {
	[ -d "$1" ] || return 1
	[ -r "$1" ] && [ -x "$1" ] || return 0
	for f in "$1/.mirror-id" "$1/host.json"; do [ ! -f "$f" ] || [ -r "$f" ] || return 0; done
	return 1
}

# odd FOLDER: what is neither a file nor a folder below it, such as links.
odd() {
	( cd "./$1" || exit 1
	find . \( -name '.cx-*' -o -name '.*.tmp' -o -name "*$NL*" \) -prune -o ! -type f ! -type d -print )
}

# add FOLDER FILE TEXT: adds a line to a list, which grows to 6 MB at most.
add() {
	( printf '%s\n' "$3" >>"$1/$2" ) || return 1
	if [ "$(wc -l <"$1/$2")" -gt ${MAXWORDS:-300000} ]; then
		tail -n 200000 "$1/$2" >"$1/.cx-$X" && mv -f "$1/.cx-$X" "$1/$2"
	fi
}
# word TEXT: adds a line to the change list.
word() {
	mkdir -p .remote || fail write .remote
	add .remote changes "$1" || fail write .remote/changes
}

# take LOCK OWNER SECONDS: a lock is a folder with the owner's name in it.
# The first word of the owner is the client: a client never runs twice at
# once, so a lock of its own is left over from a broken run.
take() {
	n=0
	while :; do
		if mkdir "$1" 2>/dev/null; then
			printf '%s\n' "$2" >"$1/owner" || { rm -rf "$1"; fail write "$1"; }
			return 0
		fi
		[ -d "$1" ] || { mkdir "$1" && rmdir "$1"; } || fail write "$1"
		o=; [ -f "$1/owner" ] && IFS= read -r o <"$1/owner"
		a=$(mt "$1"); b=$(mt "$1/owner"); [ "$b" -gt "$a" ] && a=$b
		age=$(($(now) - a))
		if [ -d "$1" ] && { [ "${o%% *}" = "${2%% *}" ] || [ "$age" -gt 600 ] || [ "$age" -lt -600 ]; }; then
			if mv "$1" "$1-old-$X" 2>/dev/null; then
				p=; [ -f "$1-old-$X/owner" ] && IFS= read -r p <"$1-old-$X/owner"
				if [ "$p" = "$o" ]; then rm -rf "$1-old-$X"; continue
				elif [ ! -e "$1" ]; then mv "$1-old-$X" "$1"; fi
			fi
		fi
		n=$((n + 1))
		[ "$n" -gt "$3" ] && { say "busy $o"; return 1; }
		[ -d "$1" ] && sleep 1
	done
}
# holds LOCK OWNER: it is still ours; also the sign of life.
holds() {
	o=; [ -f "$1/owner" ] && IFS= read -r o <"$1/owner"
	[ "$o" = "$2" ] || return 1
	touch "$1/owner"
}
drop() { holds "$1" "$2" && rm -rf "$1"; }

# parent PATH: makes the folder PATH goes into.
parent() { d=${1%/*}; [ "$d" = "$1" ] || [ -d "$d" ] || mkdir -p "./$d"; }
# prune PATH: removes the folders above PATH that are empty now, not the first.
prune() {
	d=${1%/*}
	while :; do
		case $d in */*) ;; *) return 0 ;; esac
		rmdir "./$d" 2>/dev/null || return 0
		d=${d%/*}
	done
}
`

// enter goes to the exchange's folder and checks its marker.
const enter = `
cd "$R" 2>/dev/null || fail nofolder
here
`

// answer is what a script printed after its begin line.
type answer struct {
	lines  []string // without the mark for own lines, see mine
	mark   string
	stderr string
}

// mine returns the text of an own line, ok is false for data.
func (a answer) mine(line string) (string, bool) {
	return strings.CutPrefix(line, a.mark+" ")
}

// find returns the text after the first own line that starts with word.
func (a answer) find(word string) (string, bool) {
	for _, l := range a.lines {
		if t, ok := a.mine(l); ok {
			if t == word {
				return "", true
			}
			if rest, ok := strings.CutPrefix(t, word+" "); ok {
				return rest, true
			}
		}
	}
	return "", false
}

// block returns the data lines between the own lines "word" and "end", and
// the exit code after "end". ok is false when the block is missing or was cut
// off.
func (a answer) block(word string) (data []string, code int, ok bool) {
	in := false
	for _, l := range a.lines {
		t, own := a.mine(l)
		switch {
		case !own && in:
			data = append(data, l)
		case own && !in && t == word:
			in = true
		case own && in:
			rest, isEnd := strings.CutPrefix(t, "end ")
			if !isEnd {
				return nil, 0, false
			}
			code, err := strconv.Atoi(rest)
			return data, code, err == nil
		}
	}
	return nil, 0, false
}

// parseListing reads the lines of lst; prefix goes before every path. bad
// counts names that cannot be used here.
func parseListing(lines []string, prefix string, windows bool, into Listing) (bad []string, err error) {
	for _, l := range lines {
		f := strings.SplitN(l, " ", 4)
		if len(f) != 4 {
			return nil, fmt.Errorf("the server sent a file list that cannot be read: %q", oneLine(l))
		}
		size, err1 := strconv.ParseInt(f[0], 10, 64)
		mtime, err2 := strconv.ParseInt(f[1], 10, 64)
		mode, err3 := strconv.ParseInt(f[2], 8, 64)
		p, ok := strings.CutPrefix(f[3], "./")
		if err1 != nil || err2 != nil || err3 != nil || !ok || size < 0 {
			return nil, fmt.Errorf("the server sent a file list that cannot be read: %q", oneLine(l))
		}
		if !usable(p, windows) {
			bad = append(bad, prefix+p)
			continue
		}
		into[prefix+p] = File{Size: size, Mtime: mtime, Exec: mode&0o100 != 0}
	}
	return bad, nil
}
