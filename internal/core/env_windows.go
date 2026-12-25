//go:build windows

package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

type dirs struct {
	config, state, bin, binW, scratch string
	former                            []string
}

func defaultDirs(home string, isolated bool) dirs {
	appData := filepath.Join(home, "AppData", "Roaming")
	localAppData := filepath.Join(home, "AppData", "Local")
	scratch := filepath.Join(localAppData, "Temp", "claude")
	if !isolated {
		appData = firstNonEmpty(os.Getenv("APPDATA"), appData)
		localAppData = firstNonEmpty(os.Getenv("LOCALAPPDATA"), localAppData)
		scratch = filepath.Join(os.TempDir(), "claude")
	}
	binDir := filepath.Join(localAppData, "claude-exchange")
	return dirs{
		config:  filepath.Join(appData, "claude-exchange"),
		state:   filepath.Join(localAppData, "claude-exchange", "state"),
		bin:     filepath.Join(binDir, "claude-exchange.exe"),
		binW:    filepath.Join(binDir, "claude-exchangew.exe"),
		former:  []string{filepath.Join(binDir, "cx.exe"), filepath.Join(binDir, "cxw.exe")},
		scratch: scratch,
	}
}

func defaultHostName() string { return "windows" }

// registryText reads the text name in the key path of the local machine, "" when
// there is none.
func registryText(path, name string) string {
	var key syscall.Handle
	p, _ := syscall.UTF16PtrFromString(path)
	if syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, p, 0, syscall.KEY_READ, &key) != nil {
		return ""
	}
	defer syscall.RegCloseKey(key)
	n, _ := syscall.UTF16PtrFromString(name)
	buf := make([]uint16, 256)
	size := uint32(len(buf) * 2)
	var typ uint32
	if syscall.RegQueryValueEx(key, n, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// osPretty reads the product name from the registry. Windows 11 still
// reports "Windows 10" there; the build number tells them apart.
func osPretty() string {
	read := func(name string) string { return registryText(`SOFTWARE\Microsoft\Windows NT\CurrentVersion`, name) }
	product := read("ProductName")
	if product == "" {
		return "Windows"
	}
	if build, err := strconv.Atoi(read("CurrentBuildNumber")); err == nil && build >= 22000 {
		product = strings.Replace(product, "Windows 10", "Windows 11", 1)
	}
	return product
}
