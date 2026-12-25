package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"
)

// The test program is copied to rsync.exe and plays a transfer: it starts a
// program of its own, as rsync and scp start ssh, and both wait.
func TestMain(m *testing.M) {
	file := os.Getenv("TRANSFER_FILE")
	switch os.Getenv("TRANSFER_ROLE") {
	case "":
		os.Exit(m.Run())
	case "sync":
		_ = os.Setenv("TRANSFER_ROLE", "rsync")
		_, _ = ExecRunner{}.Run(context.Background(), Command{Name: "rsync"})
	case "rsync":
		_ = os.Setenv("TRANSFER_ROLE", "ssh")
		cmd := exec.Command(os.Args[0])
		if cmd.Start() == nil {
			_ = cmd.Wait()
		}
	case "ssh":
		// Its pid and that of the program above it are the sign that both run.
		_ = os.WriteFile(file+".new", []byte(strconv.Itoa(os.Getpid())+" "+strconv.Itoa(os.Getppid())), 0o600)
		_ = os.Rename(file+".new", file)
		time.Sleep(2 * time.Minute)
	}
	os.Exit(1)
}

// waitFor waits a long time for something that takes a moment.
func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

// transfer prepares such a transfer and returns the programs that run once it
// has begun.
func transfer(t *testing.T) (running func() []*os.Process) {
	t.Helper()
	dir := t.TempDir()
	from, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to, err := os.Create(filepath.Join(dir, "rsync.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "pids")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TRANSFER_FILE", file)
	return func() (out []*os.Process) {
		t.Helper()
		waitFor(t, "the transfer did not start", func() bool { _, err := os.Stat(file); return err == nil })
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var ssh, rsync int
		if n, err := fmt.Sscan(string(data), &ssh, &rsync); n != 2 || err != nil {
			t.Fatalf("pids %q: %v", data, err)
		}
		for _, pid := range []int{ssh, rsync} {
			p, err := os.FindProcess(pid) // holds the process, so its pid stays its own
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		return out
	}
}

// ended waits until the processes are gone.
func ended(t *testing.T, all []*os.Process) {
	t.Helper()
	for _, p := range all {
		gone := make(chan struct{})
		go func() { _, _ = p.Wait(); close(gone) }()
		select {
		case <-gone:
		case <-time.After(time.Minute):
			_ = p.Kill()
			t.Errorf("process %d went on", p.Pid)
		}
	}
}

// A transfer ends with the sync that is killed: the next one starts at once.
func TestTransferEndsWithAKilledSync(t *testing.T) {
	running := transfer(t)
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "TRANSFER_ROLE=sync")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	all := running()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	ended(t, all)
}

// Stopping rsync stops the ssh it started, too.
func TestRunnerStopsChildren(t *testing.T) {
	running := transfer(t)
	t.Setenv("TRANSFER_ROLE", "rsync")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := ExecRunner{}.Run(ctx, Command{Name: "rsync"})
		result <- err
	}()
	all := running()
	cancel()
	ended(t, all)
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v", err)
	}
}

// A program in a job gives its output and exit code like any other.
func TestRunInJob(t *testing.T) {
	if size := unsafe.Sizeof(jobLimits{}); unsafe.Sizeof(uintptr(0)) == 8 && size != 144 {
		t.Fatalf("jobLimits has %d bytes, Windows wants 144", size)
	}
	cmd := exec.CommandContext(t.Context(), "cmd", "/c", "echo hello& exit 7")
	var out bytes.Buffer
	cmd.Stdout = &out
	prepare(cmd)
	err := run(cmd)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 || strings.TrimSpace(out.String()) != "hello" {
		t.Errorf("output %q, error %v", out.String(), err)
	}
}
