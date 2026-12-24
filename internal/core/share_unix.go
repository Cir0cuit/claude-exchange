//go:build !windows

package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Pseudo, memory and network file systems are never the share; network
// mounts are skipped because a stat on a dead one can hang.
var skipFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true, "tmpfs": true,
	"ramfs": true, "cgroup": true, "cgroup2": true, "securityfs": true, "pstore": true,
	"bpf": true, "debugfs": true, "tracefs": true, "configfs": true, "fusectl": true,
	"mqueue": true, "hugetlbfs": true, "autofs": true, "nsfs": true, "binfmt_misc": true,
	"efivarfs": true, "selinuxfs": true, "rpc_pipefs": true, "overlay": true, "squashfs": true,
	"nfs": true, "nfs4": true, "cifs": true, "smb3": true, "smbfs": true, "9p": true,
	"fuse.sshfs": true, "fuse.gvfsd-fuse": true, "fuse.portal": true, "fuse.rclone": true,
}

func shareCandidates() []string {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return nil
	}
	return mountCandidates(string(data))
}

// mountCandidates turns /proc/self/mounts content into <mount>/claude-exchange
// paths, in mount order, without duplicates.
func mountCandidates(mounts string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(mounts, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || skipFSTypes[f[2]] {
			continue
		}
		c := filepath.Join(unescapeMount(f[1]), ShareFolder)
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// unescapeMount decodes the octal escapes (\040 for space) of /proc/mounts.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				sb.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}
