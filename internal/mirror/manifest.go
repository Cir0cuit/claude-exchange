package mirror

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// entry is [size, mtime in unix nanoseconds] of a mirrored file's source.
type entry [2]int64

// manifest is <state dir>/manifest.json. Keys are destination paths relative
// to hosts/<host>/, always with forward slashes. Generation is the counter
// stored next to the mirror id on the share; LastVerify (RFC3339) is when
// the share itself was last compared.
type manifest struct {
	MirrorID string `json:"mirror_id"`
	// Earlier are the ids of other mirrors that this install wrote or took
	// over, the latest first.
	Earlier    []string `json:"earlier_ids,omitempty"`
	Generation int64    `json:"generation,omitempty"`
	// Partial is true when the run that wrote this did not reach its end:
	// files on the share changed and the generation there does not say so.
	Partial    bool             `json:"partial,omitempty"`
	LastVerify string           `json:"last_verify,omitempty"`
	Written    []string         `json:"written,omitempty"` // see core.OwnMirrors
	Files      map[string]entry `json:"files"`
}

func (m manifest) own() core.OwnMirrors {
	return core.OwnMirrors{IDs: append([]string{m.MirrorID}, m.Earlier...), Generation: m.Generation, Written: m.Written}
}

// written adds a last_sync to the ones that this install wrote.
func (m manifest) written(last time.Time) []string {
	out, s := m.Written, core.SyncStamp(last)
	if s != "" && !slices.Contains(out, s) {
		out = append(slices.Clone(out), s)
	}
	return out[max(0, len(out)-maxWritten):]
}

// readManifest returns an empty manifest when the file is missing. A broken
// file also yields an empty manifest, plus an error for the report.
func readManifest(path string) (manifest, error) {
	m := manifest{Files: map[string]entry{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("cannot read %s: %w", path, err)
	}
	var got manifest
	if err := json.Unmarshal(data, &got); err != nil {
		return m, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if got.Files == nil {
		got.Files = map[string]entry{}
	}
	return got, nil
}

func writeManifest(path string, m manifest) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("cannot encode the mirror manifest: %w", err)
	}
	if err := core.AtomicWrite(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("cannot save the mirror manifest: %w", err)
	}
	return nil
}
