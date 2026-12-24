//go:build linux

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpawnDetached(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	// The child records its session id and its parent's; a new session means
	// sid == its own pid.
	script := `echo "$$ $(cut -d' ' -f6 /proc/$$/stat)" > "$1"`
	if err := SpawnDetached("/bin/sh", "-c", script, "sh", out); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var data []byte
	for time.Now().Before(deadline) {
		data, _ = os.ReadFile(out)
		if len(data) > 0 && data[len(data)-1] == '\n' {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var pid, sid int
	if _, err := fmt.Sscan(string(data), &pid, &sid); err != nil {
		t.Fatalf("child output %q: %v", data, err)
	}
	if pid != sid {
		t.Errorf("child pid %d is not a session leader (sid %d)", pid, sid)
	}
	stat, _ := os.ReadFile("/proc/self/stat")
	var mySid int
	fmt.Sscanf(string(stat[strings.LastIndexByte(string(stat), ')')+2:]), "%s %d %d %d", new(string), new(int), new(int), &mySid)
	if sid == mySid {
		t.Errorf("child shares our session %d", mySid)
	}
	if err := SpawnDetached(filepath.Join(t.TempDir(), "no-such-exe")); err == nil {
		t.Error("spawning a missing executable succeeded")
	}
}
