//go:build !windows

package core

import (
	"slices"
	"testing"
)

func TestMountCandidates(t *testing.T) {
	mounts := `/dev/sda2 / btrfs rw,relatime 0 0
proc /proc proc rw 0 0
tmpfs /tmp tmpfs rw 0 0
/dev/sda3 /mnt/exchange ntfs3 rw,uid=1000 0 0
/dev/sdb1 /run/media/alex/My\040Disk exfat rw 0 0
server:/x /mnt/nfs nfs4 rw 0 0
/dev/sda3 /mnt/exchange ntfs3 rw 0 0
`
	got := mountCandidates(mounts)
	want := []string{"/claude-exchange", "/mnt/exchange/claude-exchange", "/run/media/alex/My Disk/claude-exchange"}
	if !slices.Equal(got, want) {
		t.Errorf("mountCandidates = %q, want %q", got, want)
	}
}
