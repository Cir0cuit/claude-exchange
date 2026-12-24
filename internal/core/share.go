package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrShareUnavailable is wrapped by every error that means "the
// exchange cannot be used".
var ErrShareUnavailable = errors.New("exchange not available")

// MarkerFile marks the share root.
const MarkerFile = ".cx-root"

// ShareFolder is the folder name looked for on every mounted partition.
const ShareFolder = "claude-exchange"

// ShareError carries a one-line reason why the share cannot be used.
type ShareError struct{ Reason string }

func (e *ShareError) Error() string { return ErrShareUnavailable.Error() + ": " + e.Reason }

// Unwrap makes errors.Is(err, ErrShareUnavailable) true.
func (e *ShareError) Unwrap() error { return ErrShareUnavailable }

// ShareReason returns the short reason of a share error, or err.Error() for
// any other error.
func ShareReason(err error) string {
	var se *ShareError
	if errors.As(err, &se) {
		return se.Reason
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// IsShareRoot reports whether dir contains the .cx-root marker.
func IsShareRoot(dir string) bool {
	if dir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, MarkerFile))
	return err == nil && !st.IsDir()
}

// FindShare locates the share root (DESIGN §1). override (CX_SHARE) is used
// alone when set, so tests never fall through to a real share. Otherwise the
// configured root is tried, then, when scan is true, <mount>/claude-exchange
// on every mounted partition (Linux) or drive D..Z (Windows).
func FindShare(override, configured string, scan bool) (string, error) {
	if override != "" {
		if IsShareRoot(override) {
			return absClean(override), nil
		}
		return "", &ShareError{Reason: fmt.Sprintf("CX_SHARE=%s has no %s marker", override, MarkerFile)}
	}
	if IsShareRoot(configured) {
		return absClean(configured), nil
	}
	if scan {
		for _, c := range shareCandidates() {
			if IsShareRoot(c) {
				return absClean(c), nil
			}
		}
	}
	if configured != "" {
		return "", &ShareError{Reason: fmt.Sprintf("%s is not mounted or has no %s marker", configured, MarkerFile)}
	}
	return "", &ShareError{Reason: fmt.Sprintf("no mounted drive has a %s folder with a %s marker", ShareFolder, MarkerFile)}
}

// FindShareUp walks up from start (a file or directory) to the first
// directory holding .cx-root; install uses it to find the share it runs from.
func FindShareUp(start string) (string, error) {
	dir := absClean(start)
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		if IsShareRoot(dir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", &ShareError{Reason: fmt.Sprintf("no %s marker above %s", MarkerFile, start)}
		}
		dir = parent
	}
}

func absClean(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}
