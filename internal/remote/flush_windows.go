//go:build windows

package remote

import "os"

// flush writes the files that were just put below dir to the disk, before
// anything records that they are there.
func flush(_ string, files []string) error {
	for _, p := range files {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			continue // read-only or gone again
		}
		err = f.Sync()
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
