package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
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

// OwnMirrors is what an install remembers of the mirrors it wrote.
type OwnMirrors struct {
	// IDs are their ids, the present one first.
	IDs []string
	// Generation is the last one of the present mirror.
	Generation int64
	// Written are the times it wrote as last_sync into host.json, as
	// SyncStamp gives them, the latest last. Earlier ones may be missing.
	Written []string
}

// SyncStamp is a last_sync as OwnMirrors keeps it; such texts sort by time.
func SyncStamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Has reports whether id is that of a mirror this install wrote or took over.
func (o OwnMirrors) Has(id string) bool { return id != "" && slices.Contains(o.IDs, id) }

// Wrote reports whether this install wrote the state of a mirror with one of
// its ids. Two computers have the same ids when one is a copy of the other: a
// copied home folder or a cloned disk. Then one of them finds a generation or
// a last_sync that it did not write. What is from before the first remembered
// time counts as its own, and so does a new last_sync of a version before 1.4.0
// alone: a session that was open during the update writes that, and this state
// dir does not say so.
func (o OwnMirrors) Wrote(id string, gen int64, info HostInfo) bool {
	if len(o.Written) == 0 {
		return true
	}
	if len(o.IDs) > 0 && id == o.IDs[0] && gen > o.Generation {
		return false
	}
	if len(o.IDs) > 0 && id == o.IDs[0] && gen == o.Generation && VersionBefore(info.CxVersion, PresentNames) {
		return true
	}
	s := SyncStamp(info.LastSync)
	return s < o.Written[0] || slices.Contains(o.Written, s)
}

// CopiedMirror says what to do when a mirror has the id of this install and
// another computer wrote it. where names its folder.
func CopiedMirror(where, host string) string {
	return fmt.Sprintf("another computer writes %s as this same host: one of the two is a copy of the other (a copied home folder or a cloned disk), "+
		"or this computer was restored from an older backup. On the copy, run claude-exchange install --host NAME with a name of its own; "+
		"on the computer that keeps the name, run claude-exchange install --host %s", where, host)
}

// ReadOwnMirrors reads what the install with this state dir remembers. It is
// empty for an install that never synced or lost its state.
func ReadOwnMirrors(stateDir string) OwnMirrors {
	data, err := os.ReadFile(filepath.Join(stateDir, ManifestFile))
	if err != nil {
		return OwnMirrors{}
	}
	var m struct {
		MirrorID   string   `json:"mirror_id"`
		Earlier    []string `json:"earlier_ids"`
		Generation int64    `json:"generation"`
		Written    []string `json:"written"`
	}
	if json.Unmarshal(data, &m) != nil || m.MirrorID == "" {
		return OwnMirrors{}
	}
	return OwnMirrors{IDs: append([]string{m.MirrorID}, m.Earlier...), Generation: m.Generation, Written: m.Written}
}

// OwnMirrorIDs are the ids in ReadOwnMirrors.
func OwnMirrorIDs(stateDir string) []string { return ReadOwnMirrors(stateDir).IDs }

// OwnsMirror reports whether the state dir proves that the host folder dir is
// a mirror of this install.
func OwnsMirror(stateDir, dir string) bool {
	id, _ := ReadMirrorID(dir)
	return ReadOwnMirrors(stateDir).Has(id)
}
