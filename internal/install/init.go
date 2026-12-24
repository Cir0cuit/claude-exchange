package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// layoutVersion is the content of the marker file.
const layoutVersion = "1"

// Init runs `claude-exchange init` (DESIGN §10): it creates a new exchange in the folder
// opts.Share or on the server opts.Remote, puts the program and the skill there and installs this host. A
// folder that is an exchange already is joined and not changed.
func Init(opts Options, w io.Writer) error {
	in, err := newInstaller(opts, w)
	if err != nil {
		return err
	}
	if in.opts.Share == "" && in.opts.Remote == "" {
		return errors.New("name the folder for the exchange: claude-exchange init --share PATH; every host must be able to reach it. For a folder on a server that is reached over SSH: claude-exchange init --remote SERVER:PATH")
	}
	if in.opts.Remote == noServer {
		return errors.New("claude-exchange init creates an exchange; to end the use of a server, run claude-exchange install --remote none")
	}
	in.begin()
	in.created = true
	if err := in.setServer(); err != nil {
		return err
	}
	create := in.createExchange
	if in.opts.Remote != "" {
		create = in.createWithServer
	}
	if err := create(); err != nil {
		return err
	}
	return in.setUpHost()
}

// createExchange makes opts.Share an exchange and leaves it in in.env.
func (in *installer) createExchange() error {
	root := userPath(in.env, in.opts.Share)
	is, err := checkFolder(root)
	if err != nil {
		return err
	}
	if err := in.useFolder(root); err != nil {
		return err
	}
	hasProgram := is && core.Exists(in.env.SharePath("bin", "VERSION"))
	if hasProgram {
		in.step("exchange", "%s is an exchange already; this host joins it", root)
		return nil
	}

	rel, err := findRelease(in.env, "", in.exe)
	if err != nil {
		return in.noExchangeYet(root, err)
	}
	if !is && !in.opts.DryRun {
		if err := makeFolder(root); err != nil {
			return err
		}
	}
	if is { // an earlier init stopped half way
		in.step("exchange", "%s has no program yet", root)
	} else {
		in.step("exchange", "%s %s", in.verb("created", "would create"), root)
	}
	if in.opts.DryRun {
		in.step("version", "would put claude-exchange %s there", rel.version)
		return nil
	}
	return deploy(in.env, rel, in.w)
}

// checkFolder reports whether root is an exchange; if not, it must be able to
// become one.
func checkFolder(root string) (is bool, err error) {
	is, answered := core.LookAtShare(root, core.ShareWait)
	switch {
	case !answered:
		return false, core.NoAnswer(root)
	case is:
		return true, nil
	}
	return false, emptyFolder(root)
}

// makeFolder makes the checked folder root an empty exchange.
func makeFolder(root string) error {
	if err := core.MkdirShare(root); err != nil {
		return err
	}
	if err := core.ShareRootPerm(root); err != nil {
		return fmt.Errorf("cannot protect the folder %s from other users: %w", root, err)
	}
	return core.AtomicWrite(filepath.Join(root, core.MarkerFile), []byte(layoutVersion), 0o666)
}

// emptyFolder checks that root can become an exchange: it is empty, or does
// not exist while the folder above it does. A missing folder above it is
// refused, because it usually means that the drive is not mounted.
func emptyFolder(root string) error {
	entries, err := os.ReadDir(root)
	switch {
	case err == nil && len(entries) == 0:
		return nil
	case err == nil:
		return fmt.Errorf("%s is not empty and is not an exchange (it has no %s file); choose a new folder, for example %s",
			root, core.MarkerFile, filepath.Join(root, core.ShareFolder))
	case isFile(root):
		return fmt.Errorf("%s is a file, not a folder; name a folder for the exchange", root)
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("cannot use %s for the exchange: %w", root, err)
	}
	parent := filepath.Dir(root)
	if st, err := os.Stat(parent); err != nil || !st.IsDir() {
		return fmt.Errorf("cannot create %s: there is no folder %s; mount the drive or create that folder first", root, parent)
	}
	return nil
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
