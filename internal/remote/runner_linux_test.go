package remote

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A transfer ends with the sync that is killed: the next one starts at once.
func TestTransferEndsWithAKilledSync(t *testing.T) {
	if os.Getenv("TRANSFER_AND_WAIT") != "" { // the process that is killed
		_, _ = ExecRunner{}.Run(t.Context(), Command{Name: "rsync"})
		os.Exit(1)
	}
	fifo := t.TempDir() + "/pid"
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	stub(t, "rsync", `echo $$ >"`+fifo+`"; exec sleep 60`)
	cmd := exec.Command(os.Args[0], "-test.run=^TestTransferEndsWithAKilledSync$")
	cmd.Env = append(os.Environ(), "TRANSFER_AND_WAIT=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(fifo)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line, _ := bufio.NewReader(f).ReadString('\n')
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the transfer went on")
		}
	}
}
