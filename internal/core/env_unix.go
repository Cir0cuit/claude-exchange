//go:build !windows

package core

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type dirs struct {
	config, state, bin, binW, scratch string
	former                            []string
}

func defaultDirs(home string, isolated bool) dirs {
	xdg := func(name, fallback string) string {
		if v := os.Getenv(name); v != "" && !isolated {
			return v
		}
		return filepath.Join(home, fallback)
	}
	scratch := fmt.Sprintf("/tmp/claude-%d", os.Getuid())
	if isolated {
		scratch = filepath.Join(home, "tmp", fmt.Sprintf("claude-%d", os.Getuid()))
	}
	return dirs{
		config:  filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "claude-exchange"),
		state:   filepath.Join(xdg("XDG_STATE_HOME", filepath.Join(".local", "state")), "claude-exchange"),
		bin:     filepath.Join(home, ".local", "share", "claude-exchange", "claude-exchange"),
		former:  []string{filepath.Join(home, ".local", "share", "claude-exchange", "cx")},
		scratch: scratch,
	}
}

// osRelease reads the given keys from /etc/os-release.
func osRelease() map[string]string {
	out := map[string]string{}
	f, err := os.Open("/etc/os-release")
	if err != nil {
		f, err = os.Open("/usr/lib/os-release")
		if err != nil {
			return out
		}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		out[k] = strings.Trim(v, `"'`)
	}
	return out
}

func defaultHostName() string {
	name := sanitizeHost(osRelease()["ID"])
	if name == "" {
		name = "linux"
	}
	if os.Getuid() == 0 {
		name += "-root"
	}
	return name
}

func osPretty() string {
	rel := osRelease()
	return firstNonEmpty(rel["PRETTY_NAME"], rel["NAME"], "Linux")
}
