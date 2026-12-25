//go:build !windows

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// groupFile is a variable for tests.
var groupFile = "/etc/group"

// OnlyMine returns nil when nobody but this user and root can change what is at
// path: it and every folder above it belong to one of them, and no other user
// can write there, or get there at all because a folder on the way is closed. In
// a folder above it others may write when they cannot replace what is not theirs
// (/tmp). A symlink counts as what it points to.
func OnlyMine(path string) error {
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if p, err = filepath.Abs(p); err != nil {
		return err
	}
	var open error
	for above := false; ; above = true {
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("the owner of %s cannot be told", p)
		}
		if sys.Uid != 0 && int(sys.Uid) != os.Geteuid() {
			return fmt.Errorf("%s belongs to another user", p)
		}
		mode := st.Mode()
		others := func(all, group os.FileMode) bool {
			return mode.Perm()&all != 0 || (mode.Perm()&group != 0 && !privateGroup(p, sys.Gid))
		}
		switch {
		case above && !others(0o001, 0o010):
			open = nil
		case above && mode&os.ModeSticky != 0:
		case others(0o002, 0o020):
			open = fmt.Errorf("other users can write to %s; if nobody else needs that, run: chmod go-w %s", p, ShellWord(p))
		}
		if filepath.Dir(p) == p {
			return open
		}
		p = filepath.Dir(p)
	}
}

// privateGroup reports whether the group gid has no other member than this
// user. Many systems give each user such a group and let it write to all that
// the user creates. With an access list the bits of the group stand for other
// users too.
func privateGroup(path string, gid uint32) bool {
	if gid == 0 {
		return true
	}
	if n, err := syscall.Getxattr(path, "system.posix_acl_access", nil); err == nil && n > 0 {
		return false
	}
	return int(gid) == os.Getegid() && ownGroup()
}

// ownGroup looks up the main group of this user, once. A group that is not in
// the file, or that is the main one of another account, is not private.
var ownGroup = sync.OnceValue(func() bool {
	return groupIsPrivate(readString(groupFile), readString("/etc/passwd"), os.Getegid(), os.Geteuid())
})

func groupIsPrivate(groups, users string, gid, uid int) bool {
	me := ""
	for _, l := range strings.Split(users, "\n") {
		f := strings.Split(l, ":")
		if len(f) < 4 {
			continue
		}
		switch {
		case f[2] == strconv.Itoa(uid):
			me = f[0]
		case f[3] == strconv.Itoa(gid):
			return false
		}
	}
	for _, l := range strings.Split(groups, "\n") {
		f := strings.Split(l, ":")
		if len(f) == 4 && f[2] == strconv.Itoa(gid) {
			return me != "" && !slices.ContainsFunc(strings.Split(f[3], ","), func(m string) bool { return m != "" && m != me })
		}
	}
	return false
}
