package install

import (
	"fmt"
	"io/fs"
	"os"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/mirror"
)

// maxNamedFiles is how many files and folders doctor names.
const maxNamedFiles = 5

// elevated is a variable for tests.
var elevated = core.Elevated

// doctorFiles reports the files and folders that the last sync could not
// mirror, each with the likely repair. It repairs nothing.
func doctorFiles(env *core.Env, c *checker, goos string) {
	f := mirror.Failing(env)
	then := ". Then run claude-exchange sync"
	if elevated() && !f.Elevated {
		then += " without administrator rights; one with them works and does not settle this"
	}
	by := "it was started by you or by Claude"
	if f.Background {
		by = "it ran in the background"
	}
	for i, p := range f.Files {
		if i == maxNamedFiles {
			c.warn("%d more like these; repair the ones above first", len(f.Files)-i+f.More)
			return
		}
		often := "in the last sync, " + core.FormatTime(p.Since)
		if p.Syncs > 1 {
			often = fmt.Sprintf("in %d syncs in a row, since %s", p.Syncs, core.FormatTime(p.Since))
		}
		c.bad(fmt.Sprintf("%s (%s; %s)", core.NoControls(p.Error), often, by), repair(env, p.FailedPath, goos)+then)
	}
}

// repair says in plain words how a file or folder can be mirrored again. A
// command that changes a whole folder is given only below the Claude dir.
func repair(env *core.Env, p mirror.FailedPath, goos string) string {
	path := core.NoControls(p.Path)
	switch {
	case p.Path == env.ShareRoot:
		return "free some space on the exchange"
	case core.InsideDir(env.ShareRoot, p.Path) && p.Denied:
		return "it is on the exchange; check that your user may write there"
	case !p.Denied:
		return "repair what the message names; a file that another program has open is copied when that program is done with it"
	case !core.InsideDir(env.ClaudeDir, p.Path) && goos == "windows":
		return "give your user the right to read " + path + " (Properties, Security)"
	case goos == "windows":
		all := ""
		if p.Folder {
			all = " /T"
		}
		return fmt.Sprintf(`your user may not read it. In a terminal as administrator run: icacls "%s" /reset%s (it gets the permissions of the folder above it again)`, path, all)
	}
	word := core.ShellWord(path)
	st, err := os.Lstat(p.Path)
	if err != nil || !core.InsideDir(env.ClaudeDir, p.Path) || st.Mode()&fs.ModeSymlink != 0 {
		return "your user may not read it. This shows the owner and the mode of every folder on the way: namei -l " + word
	}
	need := fs.FileMode(0o400)
	if st.IsDir() {
		need = 0o500
	}
	owner, ok := core.Owner(p.Path)
	mine, ok2 := core.Owner(env.ClaudeDir)
	switch {
	case ok && ok2 && owner != mine:
		return fmt.Sprintf("it belongs to another user. Run: sudo chown -R --reference=%s %s", core.ShellWord(env.ClaudeDir), word)
	case st.Mode().Perm()&need != need:
		return "its mode does not let your user read it. Run: chmod -R u+rX " + word
	}
	return fmt.Sprintf("owner and mode are right, so something else does not let your user read it: see getfacl %s and ls -lZd %s", word, word)
}
