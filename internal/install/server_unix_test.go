//go:build !windows

package install

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/remote"
)

// serverStub puts an ssh and an scp on PATH whose server "nas" is this
// computer. While the file it returns exists, nothing answers.
func (te *testEnv) serverStub(t *testing.T) (down string) {
	t.Helper()
	down = filepath.Join(te.pathDir, "down")
	head := `PATH="` + te.pathDir + `/server:/usr/bin:/bin"
[ ! -e "` + down + `" ] || { echo "ssh: connect to host nas port 22: Connection refused" >&2; exit 255; }
while [ "$1" != -- ]; do shift; done
shift
`
	stub(t, te.pathDir, "ssh", head+"shift\nexec \"$@\"\n")
	stub(t, te.pathDir, "scp", head+"exec cp -r -p -- \"${1#nas:}\" \"${2#nas:}\"\n")
	stub(t, filepath.Join(te.pathDir, "server"), "sync", "exit 0\n") // slow on a busy computer
	for _, name := range []string{"ssh", "scp"} {
		if got, err := exec.LookPath(name); err != nil || got != filepath.Join(te.pathDir, name) {
			t.Fatalf("%s resolves to %q (%v), not the stub", name, got, err)
		}
	}
	return down
}

// serverRelease is a release with the program that "runs" the setup.
func serverRelease(t *testing.T, version string) (exe string) {
	t.Helper()
	exe = filepath.Join(newRelease(t, version), "claude-exchange-linux-amd64")
	must(t, os.Chmod(exe, 0o755))
	return exe
}

func setup(t *testing.T, f func(Options, *bytes.Buffer) error, o Options) (string, error) {
	t.Helper()
	var out bytes.Buffer
	o.run, o.goos, o.NoScheduler = newFakeRunner().run, "linux", true
	err := f(o, &out)
	return out.String(), err
}

func doInit(o Options, w *bytes.Buffer) error    { return Init(o, w) }
func doInstall(o Options, w *bytes.Buffer) error { return Install(o, w) }

func TestNotSent(t *testing.T) {
	for _, tt := range []struct {
		name string
		res  remote.Result
		want bool
	}{
		{"done", remote.Result{}, false},
		{"error", remote.Result{Err: errors.New("x")}, true},
		{"the other sync does it", remote.Result{Busy: true}, false},
		{"a lock here", remote.Result{Busy: true, Waiting: 1}, true},
		{"a lock on the server", remote.Result{Held: "x", Waiting: 1}, true},
		{"held, and nothing waits", remote.Result{Held: "x"}, false},
	} {
		if got := notSent(tt.res); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
}

// A server: one install creates the exchange, another joins it, both with a
// local copy.
func TestServerSetup(t *testing.T) {
	root := filepath.Join(t.TempDir(), "claude-exchange")
	target := "nas:" + root
	one := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	t.Setenv("USER", "alex")
	one.fakeClaude(t)
	down := one.serverStub(t)
	exe := serverRelease(t, "3.0.0")
	setVersion(t, "3.0.0")
	if _, err := setup(t, doInit, Options{Remote: "none", exe: exe}); err == nil || !strings.Contains(err.Error(), "claude-exchange install --remote none") {
		t.Errorf("init --remote none: %v", err)
	}

	// A dry run and a join without an exchange leave nothing behind.
	out, err := setup(t, doInit, Options{Remote: target, DryRun: true, exe: exe})
	if err != nil || fileExists(root) || fileExists(one.stateDir) {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if out, err = setup(t, doInstall, Options{Remote: target, exe: exe}); err == nil || !strings.Contains(err.Error(), "claude-exchange init --remote") {
		t.Errorf("install without an exchange: %v\n%s", err, out)
	}
	if fileExists(filepath.Join(one.configDir, "config.json")) {
		t.Error("a failed install wrote the config")
	}

	out, err = setup(t, doInit, Options{Remote: target, Method: "scp", exe: exe})
	if err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	env := one.load(t)
	first := env.Host
	if !env.IsLocalCopy() || env.Config.ShareRoot != "" || env.Config.Remote == nil || env.Config.Remote.Target != target || env.Config.Remote.Method != "scp" {
		t.Errorf("config = %+v, exchange %s", env.Config, env.ShareRoot)
	}
	for path, want := range map[string]string{
		"bin/VERSION": "3.0.0\n", "bin/claude-exchange-linux-arm64": "3.0.0 claude-exchange-linux-arm64", "skill/claude-exchange/SKILL.md": skillText("3.0.0"),
	} {
		if got := readFile(t, filepath.Join(root, path)); got != want {
			t.Errorf("on the server %s holds %q", path, got)
		}
	}
	if !fileExists(filepath.Join(root, "hosts", first, ".mirror-id")) {
		t.Errorf("the mirror is not on the server:\n%s", out)
	}
	if strings.Contains(out, "fstab") {
		t.Errorf("an fstab line for the local copy:\n%s", out)
	}

	// A second run changes nothing and does not need the server.
	writeFile(t, down, "")
	out, err = setup(t, doInstall, Options{exe: exe})
	if err == nil || !strings.Contains(out, "config.json unchanged") || !strings.Contains(out, "server nas not reachable") {
		t.Errorf("install again without the server: %v\n%s", err, out)
	}
	must(t, os.Remove(down))

	// The method alone can be changed later.
	if out, err = setup(t, doInstall, Options{Method: "auto", exe: exe}); err != nil || one.load(t).Config.Remote.Method != "auto" {
		t.Errorf("another method: %v\n%s", err, out)
	}

	// An exchange in another folder is not merged with the server by itself.
	if _, err = setup(t, doInstall, Options{Share: one.share, exe: exe}); err == nil || !strings.Contains(err.Error(), "add --remote "+target) {
		t.Errorf("another exchange: %v", err)
	}

	// Doctor asks the server.
	var doc bytes.Buffer
	_ = doctor(one.load(t), &doc, newFakeRunner().run, "linux")
	if !strings.Contains(doc.String(), "ok       server "+target+" (scp, claude-exchange 3.0.0, 1 host)") {
		t.Errorf("doctor:\n%s", doc.String())
	}

	// A deploy goes there at once; an older one does not win.
	doc.Reset()
	must(t, Deploy(one.load(t), filepath.Dir(serverRelease(t, "3.1.0")), &doc))
	if got := readFile(t, filepath.Join(root, "bin", "claude-exchange-linux-amd64")); got != "3.1.0 claude-exchange-linux-amd64" {
		t.Errorf("after the deploy the server has %q:\n%s", got, doc.String())
	}
	doc.Reset()
	same := filepath.Dir(serverRelease(t, "3.1.0"))
	must(t, Deploy(one.load(t), same, &doc))
	if strings.Contains(doc.String(), "another build") || !strings.Contains(doc.String(), "Every host updates itself") {
		t.Errorf("the same deploy again:\n%s", doc.String())
	}
	doc.Reset()
	writeFile(t, filepath.Join(same, "claude-exchange-linux-arm64"), "another build of it")
	if err := Deploy(one.load(t), same, &doc); err == nil || !strings.Contains(err.Error(), "higher version number") || strings.Contains(doc.String(), "Every host updates itself") {
		t.Errorf("another build of the same version: %v\n%s", err, doc.String())
	}
	doc.Reset()
	if err := Deploy(one.load(t), filepath.Dir(exe), &doc); err == nil || !strings.Contains(err.Error(), "server nas has claude-exchange 3.1.0") || readFile(t, filepath.Join(one.load(t).ShareRoot, "bin", "VERSION")) != "3.1.0\n" {
		t.Errorf("deploy of an older release: %v\n%s", err, doc.String())
	}
	writeFile(t, down, "")
	doc.Reset()
	last := filepath.Dir(serverRelease(t, "3.2.0"))
	err = Deploy(one.load(t), last, &doc)
	if err == nil || !strings.Contains(err.Error(), "did not get claude-exchange 3.2.0") || !strings.Contains(doc.String(), "after the server has it") {
		t.Errorf("deploy without the server: %v\n%s", err, doc.String())
	}
	if got := readFile(t, filepath.Join(one.load(t).ShareRoot, "bin", "VERSION")); got != "3.2.0\n" {
		t.Errorf("the folder has %q", got)
	}
	must(t, os.Remove(down))
	must(t, Deploy(one.load(t), last, &doc))

	// Another computer.
	two := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	t.Setenv("USER", "sam")
	two.fakeClaude(t)
	two.serverStub(t)
	if os.Getuid() != 0 { // root reads every folder
		// A first sync that did not get everything ends the install, and the next
		// install does it again: the names in use are on the server.
		must(t, os.Chmod(filepath.Join(root, "hosts"), 0))
		out, err = setup(t, doInstall, Options{Remote: target, exe: exe})
		must(t, os.Chmod(filepath.Join(root, "hosts"), 0o700))
		if err == nil || !strings.Contains(err.Error(), "cannot be read") || fileExists(filepath.Join(two.configDir, "config.json")) {
			t.Errorf("install without the hosts: %v\n%s", err, out)
		}
	}
	out, err = setup(t, doInstall, Options{Remote: target, exe: exe})
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	env = two.load(t)
	if env.Host == first || !strings.Contains(out, "the name "+first+" is taken on the exchange by ") {
		t.Errorf("host = %s\n%s", env.Host, out)
	}
	if !fileExists(filepath.Join(env.ShareRoot, "hosts", first, "host.json")) || !fileExists(filepath.Join(root, "hosts", env.Host, ".mirror-id")) {
		t.Errorf("the hosts do not have each other's mirror:\n%s", out)
	}

	// Its local copy is lost: the hooks start the sync that brings it back.
	must(t, os.RemoveAll(env.ShareRoot))
	env = two.load(t)
	if !env.LocalCopyMissing() || !strings.Contains(core.ShareReason(env.ShareErr), "claude-exchange sync fetches it") {
		t.Errorf("missing copy: %v", env.ShareErr)
	}
	started := 0
	deps := hookDeps{goos: "linux", exe: exe, spawn: func(string, ...string) error { started++; return nil }}
	sessionStart(env, strings.NewReader("{}"), &bytes.Buffer{}, nil, deps)
	sessionEnd(env, deps)
	if started != 2 {
		t.Errorf("%d syncs were started, want 2", started)
	}
	doc.Reset()
	if err := doctor(env, &doc, newFakeRunner().run, "linux"); err == nil || !strings.Contains(doc.String(), "fix: run claude-exchange sync") {
		t.Errorf("doctor without the copy:\n%s", doc.String())
	}
}

// A deploy that is interrupted while it sends ends with an error, after the
// folder has the release.
func TestDeployInterrupted(t *testing.T) {
	root := filepath.Join(t.TempDir(), "claude-exchange")
	te := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	te.fakeClaude(t)
	te.serverStub(t)
	exe := serverRelease(t, "3.0.0")
	setVersion(t, "3.0.0")
	if out, err := setup(t, doInit, Options{Remote: "nas:" + root, exe: exe}); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	// The first call asks for the version there, the second one is the sync.
	asked := filepath.Join(te.pathDir, "asked")
	real := filepath.Join(te.pathDir, "real-ssh")
	must(t, os.Rename(filepath.Join(te.pathDir, "ssh"), real))
	stub(t, te.pathDir, "ssh", `[ -e "`+asked+`" ] || { : >"`+asked+`"; exec "`+real+`" "$@"; }
kill -INT $PPID
exec /bin/sleep 60
`)
	var out bytes.Buffer
	err := Deploy(te.load(t), filepath.Dir(serverRelease(t, "3.1.0")), &out)
	if err == nil || !strings.Contains(err.Error(), "did not get claude-exchange 3.1.0") || !strings.Contains(out.String(), "not sent: the sync was interrupted") {
		t.Errorf("deploy: %v\n%s", err, out.String())
	}
	if got := readFile(t, te.load(t).SharePath("bin", "VERSION")); got != "3.1.0\n" {
		t.Errorf("the folder has %q", got)
	}
}

// A host joins while one host and one shared file on the server cannot be read:
// it is set up under a free name, and the install ends with a problem.
func TestJoinWithUnreadableParts(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	root := filepath.Join(t.TempDir(), "claude-exchange")
	exe := serverRelease(t, "3.0.0")
	setVersion(t, "3.0.0")
	computer := func(user string) *testEnv {
		te := newTestEnv(t)
		t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
		t.Setenv("USER", user)
		te.fakeClaude(t)
		te.serverStub(t)
		return te
	}
	one := computer("alex")
	if out, err := setup(t, doInit, Options{Remote: "nas:" + root, Method: "scp", exe: exe}); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	first := one.load(t).Host
	writeFile(t, filepath.Join(root, "memory", "shut.md"), "x\n")
	writeFile(t, filepath.Join(root, "memory", "open.md"), "open\n")
	shut := []string{filepath.Join(root, "memory", "shut.md"), filepath.Join(root, "hosts", first)}
	for _, p := range shut {
		must(t, os.Chmod(p, 0))
	}
	open := func() {
		must(t, os.Chmod(shut[0], 0o600))
		must(t, os.Chmod(shut[1], 0o700))
	}
	t.Cleanup(open)

	two := computer("sam")
	out, err := setup(t, doInstall, Options{Remote: "nas:" + root, Method: "scp", exe: exe})
	if err == nil || !strings.Contains(err.Error(), "problems in: server (") {
		t.Errorf("install: %v\n%s", err, out)
	}
	for _, want := range []string{"hosts/" + first, "shut.md", "readable for the login on the server", "the name " + first + " is taken"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not say %q:\n%s", want, out)
		}
	}
	env := two.load(t)
	if env.HostIsDefault || env.Host == first || !fileExists(filepath.Join(root, "hosts", env.Host, ".mirror-id")) || !fileExists(env.LocalBin) {
		t.Errorf("host %q is not set up:\n%s", env.Host, out)
	}
	if got := readFile(t, env.SharePath("memory", "open.md")); got != "open\n" {
		t.Errorf("open.md = %q", got)
	}
	open()
	if out, err = setup(t, doInstall, Options{exe: exe}); err != nil || two.load(t).Host != env.Host || !fileExists(env.SharePath("hosts", first, "host.json")) {
		t.Errorf("readable again: %v\n%s", err, out)
	}

	// Another install of the folder of two, which lacks a host that is new on the
	// server, does not take its name.
	names := env.HostCandidates()
	must(t, os.RemoveAll(env.SharePath("hosts", names[0])))
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", t.TempDir())
	t.Setenv("USER", "kim")
	if out, err = setup(t, doInstall, Options{Share: env.ShareRoot, Remote: "nas:" + root, exe: exe}); err != nil || strings.Contains(out, "host:      "+names[0]+"\n") || !strings.Contains(out, "is taken") {
		t.Errorf("another install of the folder: %v\n%s", err, out)
	}
}

// A computer is cloned. The messages of claude-exchange lead both computers out of it.
func TestServerCopiedComputer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "claude-exchange")
	one := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	one.fakeClaude(t)
	one.serverStub(t)
	exe := serverRelease(t, "3.0.0")
	setVersion(t, "3.0.0")
	rules := func(te *testEnv, now, text string) {
		t.Helper()
		t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", te.configDir)
		t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", te.stateDir)
		t.Setenv("CLAUDE_EXCHANGE_CLAUDE_DIR", te.claudeDir)
		t.Setenv("CLAUDE_EXCHANGE_NOW", "2026-12-19T"+now+":00Z")
		writeFile(t, filepath.Join(te.claudeDir, "CLAUDE.md"), text)
	}
	install := func(o Options) string {
		t.Helper()
		o.exe = exe
		out, err := setup(t, doInstall, o)
		if err != nil {
			t.Fatalf("install: %v\n%s", err, out)
		}
		return out
	}
	rules(one, "10:00", "rules")
	if out, err := setup(t, doInit, Options{Remote: "nas:" + root, exe: exe}); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	name := one.load(t).Host
	top := filepath.Join(t.TempDir(), "clone")
	if out, err := exec.Command("/bin/cp", "-a", filepath.Dir(one.home), top).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
	two := &testEnv{claudeDir: filepath.Join(top, "home", ".claude"), configDir: filepath.Join(top, "config"), stateDir: filepath.Join(top, "state")}
	server := func(host, want string) {
		t.Helper()
		if got := readFile(t, filepath.Join(root, "hosts", host, "claude", "CLAUDE.md")); got != want {
			t.Errorf("the server has %q of %s, want %q", got, host, want)
		}
	}

	rules(two, "10:10", "rules of the clone")
	install(Options{})
	rules(one, "10:20", "rules of the first computer")
	if out := install(Options{}); !strings.Contains(out, "cloned disk") || !strings.Contains(out, "claude-exchange install --host "+name) {
		t.Errorf("the first computer is not told:\n%s", out)
	}
	server(name, "rules of the clone")

	rules(two, "10:30", "rules of the clone")
	install(Options{Host: "laptop"})
	server("laptop", "rules of the clone")
	rules(one, "10:40", "rules of the first computer")
	install(Options{Host: name})
	server(name, "rules of the first computer")
	for i, te := range []*testEnv{two, one, two, one} {
		text := map[*testEnv]string{one: "the first computer goes on", two: "the clone goes on"}[te]
		rules(te, "11:0"+string(rune('0'+i)), text)
		if out := install(Options{}); strings.Contains(out, "cloned disk") {
			t.Errorf("told again:\n%s", out)
		}
		server(map[*testEnv]string{one: name, two: "laptop"}[te], text)
	}
}

// A host stops using the server and keeps the exchange it has.
func TestLeaveTheServer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "claude-exchange")
	te := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	te.fakeClaude(t)
	down := te.serverStub(t)
	exe := serverRelease(t, "3.0.0")
	setVersion(t, "3.0.0")
	if out, err := setup(t, doInit, Options{Remote: "nas:" + root, exe: exe}); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	before := te.load(t)
	writeFile(t, before.SharePath("memory", "a.md"), "only here so far\n")
	host := before.Host
	writeFile(t, down, "") // the server is not needed for that

	if out, err := setup(t, doInstall, Options{Remote: "none", exe: exe, DryRun: true}); err != nil || te.load(t).Config.Remote == nil {
		t.Errorf("dry run: %v\n%s", err, out)
	}
	for range 2 { // the second time there is nothing to do
		out, err := setup(t, doInstall, Options{Remote: "none", exe: exe})
		if err != nil {
			t.Fatalf("install --remote none: %v\n%s", err, out)
		}
		env := te.load(t)
		if env.HasRemote() || env.Config.Remote != nil || env.ShareRoot != before.ShareRoot || env.Config.ShareRoot != before.ShareRoot || env.Host != host {
			t.Errorf("config = %+v, exchange %q (%v)", env.Config, env.ShareRoot, env.ShareErr)
		}
		if got := readFile(t, env.SharePath("memory", "a.md")); got != "only here so far\n" {
			t.Errorf("the note is %q", got)
		}
		if remote.Summary(env) != "" {
			t.Errorf("the status still names a server: %s", remote.Summary(env))
		}
	}
	if !fileExists(filepath.Join(root, "hosts", host, "host.json")) {
		t.Error("the mirror on the server is gone")
	}
	// And back.
	must(t, os.Remove(down))
	if out, err := setup(t, doInstall, Options{Remote: "nas:" + root, exe: exe}); err != nil || readFile(t, filepath.Join(root, "memory", "a.md")) != "only here so far\n" {
		t.Errorf("back to the server: %v\n%s", err, out)
	}
	if env := te.load(t); env.Config.ShareRoot != "" || !env.IsLocalCopy() {
		t.Errorf("config after that = %+v", env.Config)
	}
}

// A folder exchange gets a server; the next host of that folder is told.
func TestServerForFolderExchange(t *testing.T) {
	te := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	te.fakeClaude(t)
	te.serverStub(t)
	setVersion(t, "v2")
	root := filepath.Join(t.TempDir(), "claude-exchange")
	target := "nas:" + root
	exe := filepath.Join(te.share, "bin", "claude-exchange-linux-amd64")
	writeFile(t, filepath.Join(te.share, "memory", "note.md"), "older than the server\n")

	// The program that runs is the one in the folder: no release is needed.
	out, err := setup(t, doInit, Options{Remote: target, exe: exe, Host: "one"})
	if err != nil || readFile(t, filepath.Join(root, "memory", "note.md")) != "older than the server\n" {
		t.Fatalf("init: %v\n%s", err, out)
	}
	if env := te.load(t); env.ShareRoot != te.share || env.Config.ShareRoot != te.share {
		t.Errorf("exchange = %s, config %+v", env.ShareRoot, env.Config)
	}
	for _, want := range []string{" install --remote " + target + " --share FOLDER ", " install --remote " + target + "   (any other host)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not say %q:\n%s", want, out)
		}
	}
	if got := remote.KnownTargets(te.share); len(got) != 1 || got[0] != target {
		t.Errorf("KnownTargets = %q", got)
	}
	t.Setenv("CLAUDE_EXCHANGE_CONFIG_DIR", t.TempDir())
	t.Setenv("CLAUDE_EXCHANGE_STATE_DIR", t.TempDir())
	if out, err = setup(t, doInstall, Options{exe: exe, Host: "two"}); err != nil || !strings.Contains(out, "run claude-exchange install --remote "+target) {
		t.Errorf("another host of the folder: %v\n%s", err, out)
	}
}

func TestServerOptions(t *testing.T) {
	newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", "")
	for _, tt := range []struct {
		o    Options
		want string
	}{
		{Options{Remote: "/mnt/x"}, "needs a host and a folder"},
		{Options{Remote: "nas:x", Method: "ftp"}, "use auto, rsync or scp"},
		{Options{Method: "scp"}, "name it with --remote"},
		{Options{Remote: "none", Method: "scp"}, "--remote none"},
	} {
		if _, err := setup(t, doInstall, tt.o); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%+v: %v, want %q", tt.o, err, tt.want)
		}
	}
	t.Setenv("CLAUDE_EXCHANGE_REMOTE", "off")
	if _, err := setup(t, doInstall, Options{Remote: "nas:x"}); err == nil || !strings.Contains(err.Error(), "CLAUDE_EXCHANGE_REMOTE") {
		t.Errorf("with CLAUDE_EXCHANGE_REMOTE: %v", err)
	}
}
