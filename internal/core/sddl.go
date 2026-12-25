package core

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ErrOtherUser is wrapped by OnlyMine for what another user owns.
var ErrOtherUser = errors.New("belongs to another user")

// The rights in an access list of Windows that let an account change a file, or
// put another one in its place.
const (
	aclDeleteChild = 0x40
	aclReplace     = 0x10000 | 0x40000 | 0x80000 | 0x10000000 // delete, change the list, take it over, everything
	aclWrite       = aclReplace | aclDeleteChild | 0x2 | 0x4 | 0x40000000
)

// aclRights are the names of the rights in the text form (SDDL).
var aclRights = map[string]uint32{
	"GA": 0x10000000, "GX": 0x20000000, "GW": 0x40000000, "GR": 0x80000000,
	"FA": 0x1f01ff, "FR": 0x120089, "FW": 0x120116, "FX": 0x1200a0,
	"SD": 0x10000, "RC": 0x20000, "WD": 0x40000, "WO": 0x80000,
	"CC": 0x1, "DC": 0x2, "LC": 0x4, "SW": 0x8, "RP": 0x10, "WP": 0x20, "DT": 0x40, "LO": 0x80, "CR": 0x100,
}

// aclAdmins are the accounts that can change every file anyway: the system,
// the administrators, the built-in administrator and the installer of Windows.
// CO and OW stand for the owner, who is checked.
var aclAdmins = []string{"SY", "BA", "LA", "CO", "OW", "S-1-5-18", "S-1-5-32-544",
	"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"}

// sddlOnlyMine is OnlyMine for one file or folder of Windows, from its owner and
// access list as text. me is the identifier of this user. For a folder above the
// file only the rights to replace what is in it count.
func sddlOnlyMine(sddl, me string, above bool) error {
	trusted := func(account string) bool { return account == me || slices.Contains(aclAdmins, account) }
	owner, list := "", ""
	if at := strings.Index(sddl, "D:"); at >= 0 {
		owner, list = sddl[:at], sddl[at+2:]
	}
	owner, _, _ = strings.Cut(strings.TrimPrefix(owner, "O:"), "G:")
	if !trusted(owner) {
		return ErrOtherUser
	}
	flags, entries, found := strings.Cut(list, "(")
	if !found || strings.Contains(flags, "NO_ACCESS_CONTROL") {
		return fmt.Errorf("it has no access list")
	}
	bad := uint32(aclWrite)
	if above {
		bad = aclReplace | aclDeleteChild
	}
	entries, _, _ = strings.Cut(entries, "S:")
	for _, e := range strings.Split(entries, "(") {
		e, _, _ = strings.Cut(e, ")")
		f := strings.Split(e, ";")
		if len(f) < 6 {
			return fmt.Errorf("its access list cannot be read")
		}
		// Only what allows counts, and not what is just for new files in it.
		if !strings.HasPrefix(f[0], "A") && !strings.HasPrefix(f[0], "XA") || hasPair(f[1], "IO") || trusted(f[5]) {
			continue
		}
		if aclMask(f[2])&bad != 0 {
			return fmt.Errorf("other users can write to it")
		}
	}
	return nil
}

func hasPair(s, pair string) bool {
	for i := 0; i+1 < len(s); i += 2 {
		if s[i:i+2] == pair {
			return true
		}
	}
	return false
}

// aclMask reads rights such as 0x1301bf or FRFX. What it does not know counts as
// every right.
func aclMask(s string) uint32 {
	const all = ^uint32(0)
	if strings.HasPrefix(s, "0") {
		n, err := strconv.ParseUint(s, 0, 32)
		if err != nil {
			return all
		}
		return uint32(n)
	}
	var mask uint32
	for i := 0; i < len(s); i += 2 {
		m, ok := aclRights[s[i:min(i+2, len(s))]]
		if !ok {
			return all
		}
		mask |= m
	}
	return mask
}
