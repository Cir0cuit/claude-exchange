package bank

import (
	"errors"
	"io/fs"
	"os"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// Reindex writes memory/MEMORY.md and tools/INDEX.md again, after files in
// those areas came from a server. An area that does not exist is left alone.
// The caller holds core.BankLock.
func Reindex(env *core.Env) error {
	var errs []error
	for area, write := range map[string]func(string) error{memoryArea: writeMemoryIndex, toolsArea: writeToolIndex} {
		dir, err := areaDir(env, area)
		if err != nil {
			return err
		}
		if _, err := os.Stat(dir); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		if err := write(dir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
