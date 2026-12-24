// Package skill holds the exchange skill inside the program, so that an
// install does not depend on a copy on the exchange (DESIGN §10).
package skill

import (
	"embed"
	"io/fs"
)

//go:embed all:claude-exchange
var files embed.FS

// Exchange is the skill's folder: SKILL.md and what goes with it.
func Exchange() fs.FS {
	sub, err := fs.Sub(files, "claude-exchange")
	if err != nil {
		panic(err) // the path is a constant
	}
	return sub
}
