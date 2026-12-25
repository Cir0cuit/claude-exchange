package install

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// mountEntry is one line of /proc/self/mounts.
type mountEntry struct{ device, dir, fstype string }

func parseMounts(text string) []mountEntry {
	var out []mountEntry
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[0], "#") {
			continue
		}
		out = append(out, mountEntry{unescapeOctal(f[0]), unescapeOctal(f[1]), f[2]})
	}
	return out
}

// mountOf returns the mount that holds path: the longest mount point that
// is path itself or one of its parents.
func mountOf(mounts []mountEntry, path string) (mountEntry, bool) {
	var best mountEntry
	found := false
	for _, m := range mounts {
		if m.dir == path || m.dir == "/" || strings.HasPrefix(path, strings.TrimSuffix(m.dir, "/")+"/") {
			if !found || len(m.dir) >= len(best.dir) {
				best, found = m, true
			}
		}
	}
	return best, found
}

// inFstab reports whether fstab mounts something on dir.
func inFstab(fstab, dir string) bool {
	for _, m := range parseMounts(fstab) {
		if filepath.Clean(m.dir) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// volatileFS are file systems an fstab line makes no sense for.
var volatileFS = map[string]bool{"tmpfs": true, "ramfs": true, "overlay": true, "squashfs": true}

// fstabSuggestion returns "" when the share is not on a local partition or its
// mount point is in fstab, else
// a line the user can add. uuidOf maps a device to its file system UUID
// ("" when unknown).
func fstabSuggestion(shareRoot, mountsText, fstabText string, uuidOf func(string) string, uid, gid int) (mountPoint, line string) {
	m, ok := mountOf(parseMounts(mountsText), shareRoot)
	// Only a local partition: the device of a network mount (server:/path,
	// //server/share) or of a FUSE file system is no /dev path.
	if !ok || m.dir == "/" || volatileFS[m.fstype] || !strings.HasPrefix(m.device, "/dev/") {
		return "", ""
	}
	if inFstab(fstabText, m.dir) {
		return m.dir, ""
	}
	spec := m.device
	if u := uuidOf(m.device); u != "" {
		spec = "UUID=" + u
	}
	opts := "defaults"
	switch m.fstype {
	case "ntfs3", "ntfs", "fuseblk":
		opts = fmt.Sprintf("uid=%d,gid=%d,umask=077,windows_names,noatime", uid, gid)
	case "vfat", "exfat":
		opts = fmt.Sprintf("uid=%d,gid=%d,umask=077,noatime", uid, gid)
	}
	fstype := m.fstype
	if fstype == "fuseblk" {
		fstype = "ntfs-3g"
	}
	opts += ",nofail," + orderOptions(m.device, uid)
	return m.dir, fmt.Sprintf("%s %s %s %s 0 0", spec, escapeOctal(m.dir), fstype, opts)
}

// closeMount says how to keep other accounts out of a partition that the
// options of its fstab line do not close: ntfs3 gives the top folder mode 0777
// whatever umask says, and keeps a mode that was set.
func closeMount(dir, line string) string {
	if !strings.Contains(line, " ntfs3 ") {
		return ""
	}
	return "\n           When it is mounted by that line, keep other accounts out: chmod 700 " + core.ShellWord(dir)
}

// uuidFromDisk looks the device up in /dev/disk/by-uuid (read only).
func uuidFromDisk(device string) string {
	const dir = "/dev/disk/by-uuid"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	devReal, err := filepath.EvalSymlinks(device)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if target, err := filepath.EvalSymlinks(filepath.Join(dir, e.Name())); err == nil && target == devReal {
			return e.Name()
		}
	}
	return ""
}

// unescapeOctal decodes the \040-style escapes of mounts and fstab.
func unescapeOctal(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			var n int
			if _, err := fmt.Sscanf(s[i+1:i+4], "%3o", &n); err == nil && n < 256 {
				sb.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func escapeOctal(s string) string {
	r := strings.NewReplacer(" ", `\040`, "\t", `\011`)
	return r.Replace(s)
}
