// Command claude-exchange is the claude-exchange CLI, hook handler and MCP server.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/app"
	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/digest"
	"github.com/Cir0cuit/claude-exchange/internal/install"
	"github.com/Cir0cuit/claude-exchange/internal/mcp"
	"github.com/Cir0cuit/claude-exchange/internal/review"
)

func main() {
	if code, done := install.HandOver(os.Args[1:]); done {
		os.Exit(code)
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func usage() string {
	return `claude-exchange — exchange Claude Code data between the hosts of one person: computers
and the operating systems on them

Usage: claude-exchange <command> [--key value]… [--flag]

Exchange commands (the same as the tools of the MCP server):
  ` + strings.Join(app.Commands(), ", ") + `
Setup and plumbing:
  init --share PATH | --remote SERVER:PATH [--share PATH]
       [--method auto|rsync|scp] [--host NAME] [--no-scheduler] [--dry-run]
             create a new exchange in a folder, or on a server that is
             reached over SSH, and install this host
  install [--share PATH] [--remote SERVER:PATH] [--method auto|rsync|scp]
       [--host NAME] [--no-scheduler] [--dry-run]
             join an exchange that exists; --remote none ends the use of a
             server; this host goes on with its folder or local copy
  deploy [--from DIR]
             put the release in DIR (default: the folder of this program) on
             the exchange; every host then updates itself
  uninstall [--dry-run]
  doctor     check config, exchange, hooks, MCP registration and scheduler
  mcp        run the stdio MCP server
  hook session-start|session-end
  review [--notes FILE] [--timeout 60m] [--no-open]
             show what is to review on one local page in the browser, wait
             for the user's answer there (60 minutes at most) and print it
  version

"claude-exchange help <command>" or "claude-exchange <command> --help" describes a command's options.
`
}

// setupHelp says what the commands do that are not exchange tools.
var setupHelp = map[string]string{
	"init":      "create a new exchange, in a folder or on a server, and set up this host",
	"install":   "join an exchange that exists, or change the setup of this host",
	"deploy":    "put a release on the exchange; every host then updates itself",
	"uninstall": "remove claude-exchange from this host; the exchange stays",
	"doctor":    "check the setup of this host and say how to repair it; it has no options",
	"mcp":       "run the MCP server on stdin and stdout; Claude Code starts it",
	"hook":      "run a session hook, session-start or session-end; Claude Code starts it",
	"review":    "show what is to review on a local page in the browser and wait for the answer",
	"version":   "print the version",
}

func isHelp(arg string) bool { return arg == "-h" || arg == "-help" || arg == "--help" }

func run(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(argv) == 0 {
		fmt.Fprint(stdout, usage())
		return 0
	}
	cmd, rest := argv[0], argv[1:]
	if text, ok := setupHelp[cmd]; ok && len(rest) > 0 && isHelp(rest[0]) {
		fmt.Fprintf(stdout, "claude-exchange %s: %s\n", cmd, text)
		stderr = stdout // where the list of options goes
		switch cmd {
		case "doctor", "mcp", "hook", "version":
			return 0
		}
	}
	switch cmd {
	case "help", "-h", "--help":
		if len(rest) > 0 {
			if tool, ok := app.ToolForCommand(rest[0]); ok {
				fmt.Fprint(stdout, app.Usage(tool))
				return 0
			}
			if _, ok := setupHelp[rest[0]]; ok {
				return run([]string{rest[0], "--help"}, stdin, stdout, stdout)
			}
		}
		fmt.Fprint(stdout, usage())
		return 0
	case "version", "--version":
		fmt.Fprintf(stdout, "claude-exchange %s (%s/%s)\n", core.Version, runtime.GOOS, runtime.GOARCH)
		return 0
	case "hook":
		return runHook(rest, stdin, stdout, stderr)
	case "mcp":
		srv := &mcp.Server{Load: core.Load, Log: stderr}
		if err := srv.Serve(stdin, stdout); err != nil {
			return fail(stderr, err)
		}
		return 0
	case "init":
		return runSetup("init", install.Init, rest, stdout, stderr)
	case "install":
		return runSetup("install", install.Install, rest, stdout, stderr)
	case "deploy":
		return runDeploy(rest, stdout, stderr)
	case "uninstall":
		fs := newFlags("uninstall", stderr)
		dry := fs.Bool("dry-run", false, "show what would be removed")
		if err := parseFlags(fs, rest, stderr); errors.Is(err, flag.ErrHelp) {
			return 0
		} else if err != nil {
			return 1
		}
		if err := install.Uninstall(install.Options{DryRun: *dry}, stdout); err != nil {
			return fail(stderr, err)
		}
		return 0
	case "review":
		return runReview(rest, stdout, stderr)
	case "doctor":
		env, err := core.Load()
		if err != nil {
			return fail(stderr, err)
		}
		if err := install.Doctor(env, stdout); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	tool, ok := app.ToolForCommand(cmd)
	if !ok {
		fmt.Fprintf(stderr, "claude-exchange: unknown command %q\n\n%s", cmd, usage())
		return 1
	}
	return runTool(tool, rest, stdout, stderr)
}

func runTool(tool string, argv []string, stdout, stderr io.Writer) int {
	parsed, err := app.ParseCLI(tool, argv)
	if errors.Is(err, app.ErrHelp) {
		fmt.Fprint(stdout, app.Usage(tool))
		return 0
	}
	if err != nil {
		return fail(stderr, err)
	}
	env, err := core.Load()
	if err != nil {
		return fail(stderr, err)
	}
	var out string
	if tool == "sync" {
		var progress func(string)
		if !parsed.Quiet {
			progress = func(line string) { fmt.Fprintln(stderr, line) }
		}
		out, err = app.Sync(env, parsed, progress)
	} else {
		out, err = app.CallFromTerminal(env, tool, parsed.Args)
	}
	if err != nil {
		// A quiet sync (timer, logout) without the share is normal when
		// another host left the exchange unmountable: say so, but succeed.
		if parsed.Quiet && errors.Is(err, core.ErrShareUnavailable) {
			fmt.Fprintf(stderr, "claude-exchange: %v\n", err)
			return 0
		}
		return fail(stderr, err)
	}
	if !parsed.Quiet {
		fmt.Fprint(stdout, out)
	}
	return 0
}

// runHook never fails: hooks must not break the session (DESIGN §10).
func runHook(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	which := ""
	if len(argv) > 0 {
		which = argv[0]
	}
	switch which {
	case "session-start":
		install.HookSessionStart(stdin, stdout, digest.SessionStart)
	case "session-end":
		install.HookSessionEnd(stdin)
	default:
		fmt.Fprintf(stderr, "claude-exchange: unknown hook %q; use session-start or session-end\n", which)
	}
	return 0
}

// runReview is `claude-exchange review`: one local page for a whole review. It waits in
// the foreground for the user's answer or its deadline; it is not an MCP
// tool, and no hook or timer starts it.
func runReview(argv []string, stdout, stderr io.Writer) int {
	fs := newFlags("review", stderr)
	opt := review.Options{Stderr: stderr}
	fs.StringVar(&opt.NotesPath, "notes", "", "JSON file with a note and a suggestion per item id")
	fs.DurationVar(&opt.Timeout, "timeout", review.DefaultTimeout, "how long the page waits for an answer (at most 60m)")
	fs.BoolVar(&opt.NoOpen, "no-open", false, "print the address and do not start a browser")
	if err := parseFlags(fs, argv, stderr); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return review.ExitError
	}
	if opt.Timeout <= 0 {
		fmt.Fprintln(stderr, "claude-exchange review: --timeout must be a time such as 30m, 60m at most")
		return review.ExitError
	}
	env, err := core.Load()
	if err != nil {
		return fail(stderr, err)
	}
	return review.Run(env, opt, stdout)
}

// runSetup is `init` and `install`: the same options, another first step.
func runSetup(name string, setUp func(install.Options, io.Writer) error, argv []string, stdout, stderr io.Writer) int {
	fs := newFlags(name, stderr)
	opts := install.Options{}
	share := "folder of the exchange (the one holding .cx-root)"
	if name == "init" {
		share = "empty or new folder for the exchange, which every host can reach"
	}
	fs.StringVar(&opts.Host, "host", "", "name of this host on the exchange (default: the operating system, e.g. fedora)")
	fs.StringVar(&opts.Share, "share", "", share)
	fs.StringVar(&opts.Remote, "remote", "", "folder of the exchange on a server, as [user@]host:path; host is a name that ssh knows. Without --share this host keeps a local copy of it. For install, none ends the use of a server")
	fs.StringVar(&opts.Method, "method", "", "how files go to the server: auto, rsync or scp (default auto)")
	fs.BoolVar(&opts.NoScheduler, "no-scheduler", false, "no sync every 15 minutes and none at logout; the session hooks still sync")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "show what would be done")
	if err := parseFlags(fs, argv, stderr); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 1
	}
	opts.Status = func(env *core.Env) string {
		out, err := app.CallFromTerminal(env, "status", nil)
		if err != nil {
			return err.Error()
		}
		return out
	}
	if err := setUp(opts, stdout); err != nil {
		return fail(stderr, err)
	}
	return 0
}

func runDeploy(argv []string, stdout, stderr io.Writer) int {
	fs := newFlags("deploy", stderr)
	from := fs.String("from", "", "folder of an unpacked release (default: the folder of this program)")
	if err := parseFlags(fs, argv, stderr); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 1
	}
	env, err := core.Load()
	if err != nil {
		return fail(stderr, err)
	}
	if err := install.Deploy(env, *from, stdout); err != nil {
		return fail(stderr, err)
	}
	return 0
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("claude-exchange "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func parseFlags(fs *flag.FlagSet, argv []string, stderr io.Writer) error {
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "%s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		return errors.New("unexpected argument")
	}
	return nil
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "claude-exchange: %v\n", err)
	return 1
}
