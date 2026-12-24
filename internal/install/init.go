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

// Init runs `cx init` (DESIGN §10): it creates a new exchange in the folder
// opts.Share, puts the program and the skill there and installs this host. A
// folder that is an exchange already is joined and not changed.
func Init(opts Options, w io.Writer) error {
	in, err := newInstaller(opts, w)
	if err != nil {
		return err
	}
	if in.opts.Share == "" {
		return errors.New("name the folder for the exchange: cx init --share PATH; every host must be able to reach it")
	}
	in.begin()
	if err := in.createExchange(); err != nil {
		return err
	}
	return in.setUpHost()
}

// createExchange makes opts.Share an exchange and leaves it in in.env.
func (in *installer) createExchange() error {
	root := userPath(in.env, in.opts.Share)
	is, answered := core.LookAtShare(root, core.ShareWait)
	if !answered {
		return core.NoAnswer(root)
	}
	in.env.ShareRoot, in.env.ShareErr = root, nil
	hasProgram := is && core.Exists(in.env.SharePath("bin", "VERSION"))
	if hasProgram {
		in.step("exchange", "%s is an exchange already; this host joins it", root)
		return nil
	}

	// Both checks come before anything is created.
	if !is {
		if err := emptyFolder(root); err != nil {
			return err
		}
	}
	rel, err := findRelease(in.env, "", in.exe)
	if err != nil {
		return err
	}
	if !is && !in.opts.DryRun {
		if err := core.MkdirShare(root); err != nil {
			return err
		}
		if err := core.AtomicWrite(filepath.Join(root, core.MarkerFile), []byte(layoutVersion), 0o666); err != nil {
			return err
		}
	}
	if is { // an earlier init stopped half way
		in.step("exchange", "%s has no program yet", root)
	} else {
		in.step("exchange", "%s %s", in.verb("created", "would create"), root)
	}
	if in.opts.DryRun {
		in.step("version", "would put cx %s there", rel.version)
		return nil
	}
	return deploy(in.env, rel, in.w)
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
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("cannot use %s for the exchange: %w", root, err)
	}
	parent := filepath.Dir(root)
	if st, err := os.Stat(parent); err != nil || !st.IsDir() {
		return fmt.Errorf("cannot create %s: there is no folder %s; mount the drive or create that folder first", root, parent)
	}
	return nil
}
