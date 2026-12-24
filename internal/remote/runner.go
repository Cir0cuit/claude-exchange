package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// Command is one call of ssh, scp or rsync.
type Command struct {
	Name  string // "ssh", "scp" or "rsync"
	Args  []string
	Stdin []byte
}

// Output is what a finished command left.
type Output struct {
	Stdout []byte
	Stderr string
	Code   int // exit code
}

// Runner starts the programs this package needs. Tests replace it.
type Runner interface {
	// Run runs the command to its end. An error means that it could not be
	// started or was stopped by ctx; a failure of the command itself is in
	// Output.Code.
	Run(ctx context.Context, c Command) (Output, error)
	// Has reports whether the program is installed here.
	Has(name string) bool
}

// killWait is how long a stopped program may take to end by itself.
const killWait = 3 * time.Second

// maxStderr limits what is kept of the messages of a command.
const maxStderr = 64 << 10

// ExecRunner is the real Runner.
type ExecRunner struct{}

// Has implements Runner.
func (ExecRunner) Has(name string) bool {
	_, err := lookProgram(name)
	return err == nil
}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, c Command) (Output, error) {
	var out Output
	exe, err := lookProgram(c.Name)
	if err != nil {
		return out, &Error{Kind: KindNoClient, Detail: fmt.Sprintf("the program %s is not installed on this host", c.Name)}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	// The messages go to a file, not a pipe: a connection that ssh shares in
	// the background (ControlPersist) keeps a pipe open and would be waited
	// for.
	errFile, err := os.CreateTemp("", "claude-exchange-ssh-*.tmp")
	if err != nil {
		return out, fmt.Errorf("cannot create a temporary file: %w", err)
	}
	defer func() {
		errFile.Close()
		os.Remove(errFile.Name())
	}()
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, exe, c.Args...)
	cmd.Dir = os.TempDir() // never keeps the share busy
	cmd.Stdin = bytes.NewReader(c.Stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = errFile
	cmd.WaitDelay = killWait
	prepare(cmd)
	err = cmd.Run()
	out.Stdout = stdout.Bytes()
	if _, serr := errFile.Seek(0, io.SeekStart); serr == nil {
		text, _ := io.ReadAll(io.LimitReader(errFile, maxStderr))
		out.Stderr = string(text)
	}
	if ctx.Err() != nil {
		return out, context.Cause(ctx)
	}
	var exit *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		return out, nil
	case errors.As(err, &exit):
		if out.Code = exit.ExitCode(); out.Code == 0 {
			out.Code = -1
		}
		return out, nil
	}
	// A server that closes the connection early breaks the pipe to stdin.
	if cmd.ProcessState != nil {
		out.Code = cmd.ProcessState.ExitCode()
		return out, nil
	}
	return out, fmt.Errorf("cannot start %s: %w", exe, err)
}
