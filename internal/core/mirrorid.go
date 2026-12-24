package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// MirrorIDFile is the file in hosts/<host>/ that names the mirror: a random
// id and the generation, "<id> <generation>" (DESIGN §3).
const MirrorIDFile = ".mirror-id"

// ManifestFile is the file in the state dir that lists what this install
// mirrored. Only one install has the state dir, so the mirror ids in it prove
// which mirrors on an exchange are its own.
const ManifestFile = "manifest.json"

// ParseMirrorID reads "<id> <generation>", or the older "<id>" alone
// (generation 0). Only the first line counts.
func ParseMirrorID(s string) (id string, gen int64) {
	line, _, _ := strings.Cut(s, "\n")
	f := strings.Fields(line)
	if len(f) == 0 {
		return "", 0
	}
	if len(f) > 1 {
		gen, _ = strconv.ParseInt(f[1], 10, 64)
	}
	return f[0], gen
}

// ReadMirrorID reads the mirror id in the host folder dir, "" when there is
// none.
func ReadMirrorID(dir string) (id string, gen int64) {
	data, err := os.ReadFile(filepath.Join(dir, MirrorIDFile))
	if err != nil {
		return "", 0
	}
	return ParseMirrorID(string(data))
}

// OwnMirrorIDs are the ids of the mirrors that the install with this state dir
// wrote, the present one first. It is empty for an install that never synced
// or lost its state.
func OwnMirrorIDs(stateDir string) []string {
	data, err := os.ReadFile(filepath.Join(stateDir, ManifestFile))
	if err != nil {
		return nil
	}
	var m struct {
		MirrorID string   `json:"mirror_id"`
		Earlier  []string `json:"earlier_ids"`
	}
	if json.Unmarshal(data, &m) != nil || m.MirrorID == "" {
		return nil
	}
	return append([]string{m.MirrorID}, m.Earlier...)
}

// OwnsMirror reports whether the state dir proves that the host folder dir is
// a mirror of this install.
func OwnsMirror(stateDir, dir string) bool {
	id, _ := ReadMirrorID(dir)
	return id != "" && slices.Contains(OwnMirrorIDs(stateDir), id)
}
