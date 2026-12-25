package install

import (
	"path/filepath"
	"strings"
	"testing"
)

// showUnit fakes what systemctl show prints for the mount and for the user's
// systemd.
func showUnit(f *fakeRunner, dir, before, fragment string) {
	f.outputs["systemctl show --property=Before,FragmentPath,SourcePath -- "+dir] =
		"FragmentPath=" + fragment + "\nBefore=" + before + "\nSourcePath="
	f.outputs["systemctl show --property=After -- user@1000.service"] =
		"After=basic.target systemd-user-sessions.service user-1000.slice"
}

func TestLateLastSync(t *testing.T) {
	const (
		generated = "/run/systemd/generator/mnt-x.mount"
		local     = "UUID=AB  /mnt/x\tntfs3 uid=1000,nofail 0 0"
		option    = "x-systemd.before=user@1000.service"
	)
	tests := []struct {
		name, device, before, fragment, fstab string
		fix                                   string // "" when the order is right
	}{
		{"nofail", "/dev/sda3", "umount.target", generated, "# UUID=AB /mnt/x ntfs3 a 0 0\n" + local,
			"UUID=AB  /mnt/x\tntfs3 uid=1000,nofail," + option + ",x-systemd.device-timeout=15s 0 0\n"},
		{"a time limit that is there stays", "/dev/sda3", "umount.target", generated, "UUID=AB /mnt/x ext4 nofail,x-systemd.device-timeout=5s 0 2",
			"UUID=AB /mnt/x ext4 nofail,x-systemd.device-timeout=5s," + option + " 0 2\n"},
		{"unlocked with a passphrase", "/dev/mapper/luks-1", "umount.target", generated, "UUID=AB /mnt/x ext4 nofail 0 2",
			"UUID=AB /mnt/x ext4 nofail," + option + " 0 2\n"},
		{"network", "//nas/share", "umount.target", generated, "//nas/share /mnt/x cifs nofail,_netdev 0 0",
			"//nas/share /mnt/x cifs nofail,_netdev," + option + ",x-systemd.mount-timeout=15s 0 0\n"},
		{"fstab changed, systemd not told", "/dev/sda3", "umount.target", generated, "UUID=AB /mnt/x ntfs3 nofail," + option + " 0 0",
			"run: sudo systemctl daemon-reload"},
		{"mount unit", "/dev/sda3", "multi-user.target umount.target", "/etc/systemd/system/mnt-x.mount", "",
			"[Unit] of /etc/systemd/system/mnt-x.mount, add the line\n           Before=user@1000.service"},
		{"mounted by hand", "/dev/no-such-disk", "umount.target", "", "", "/dev/no-such-disk /mnt/x ntfs3 uid=1000"},
		{"network, by hand", "//nas/share", "umount.target", "", "", "mount it from "},
		{"ordered", "/dev/sda3", "user@1000.service umount.target", generated, local, ""},
		{"for another user", "/dev/sda3", "user@1001.service umount.target", generated, local, option},
		{"without nofail", "/dev/sda3", "local-fs.target umount.target", generated, local, ""},
		{"network without nofail", "//nas/share", "remote-fs.target umount.target", generated, local, ""},
		{"before all logins", "/dev/sda3", "systemd-user-sessions.service umount.target", generated, local, ""},
		{"no systemd", "/dev/sda3", "", "", local, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			te := newTestEnv(t)
			env := te.load(t)
			env.ShareRoot = "/mnt/x/claude-exchange"
			fakeMounts(t, tc.device+" /mnt/x ntfs3 rw 0 0\n", tc.fstab)
			f := newFakeRunner()
			showUnit(f, "/mnt/x", tc.before, tc.fragment)
			what, fix := lateLastSync(env, f.run, 1000)
			if (what == "") != (tc.fix == "") || !strings.Contains(fix, tc.fix) {
				t.Errorf("got (%q, %q), want a fix with %q", what, fix, tc.fix)
			}
		})
	}
}

func fakeMounts(t *testing.T, mounts, fstab string) {
	t.Helper()
	dir := t.TempDir()
	oldMounts, oldFstab := mountsFile, fstabFile
	t.Cleanup(func() { mountsFile, fstabFile = oldMounts, oldFstab })
	mountsFile, fstabFile = filepath.Join(dir, "mounts"), filepath.Join(dir, "fstab")
	writeFile(t, mountsFile, "/dev/sda1 / ext4 rw 0 0\n"+mounts)
	writeFile(t, fstabFile, fstab)
}
