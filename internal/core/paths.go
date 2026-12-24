package core

import (
	"runtime"
	"strings"
)

// NativePath turns a Unix-style path that a Windows shell hands out into a
// Windows path: Git Bash writes C:\Users as /c/Users, WSL as /mnt/c/Users.
// Other paths, and every path on other systems, are returned unchanged.
func NativePath(p string) string {
	if runtime.GOOS != "windows" {
		return p
	}
	return driveFromUnix(p)
}

// driveFromUnix maps /c/rest and /mnt/c/rest to C:\rest.
func driveFromUnix(p string) string {
	rest, ok := strings.CutPrefix(p, "/mnt/")
	if !ok {
		rest, ok = strings.CutPrefix(p, "/")
	}
	if !ok || len(rest) == 0 {
		return p
	}
	d := rest[0]
	if !(d >= 'a' && d <= 'z' || d >= 'A' && d <= 'Z') || (len(rest) > 1 && rest[1] != '/') {
		return p
	}
	tail := strings.ReplaceAll(strings.TrimPrefix(rest[1:], "/"), "/", `\`)
	return strings.ToUpper(string(d)) + `:\` + tail
}
