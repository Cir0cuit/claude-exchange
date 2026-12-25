package bank

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

const (
	toolsArea    = "tools"
	toolManifest = "tool.json"
	toolIndex    = "INDEX.md"
	prevDir      = ".prev"
)

// Manifest is tools/<name>/tool.json. Dir is not stored: it is the tool's
// absolute folder on this host, filled in by Tools and ToolSave.
type Manifest struct {
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Entry         string   `json:"entry"`
	Language      string   `json:"language"`
	Run           string   `json:"run"`
	OS            []string `json:"os"`
	Interpreter   string   `json:"interpreter"`
	Deps          Deps     `json:"deps"`
	Params        string   `json:"params"`
	SideEffects   string   `json:"side_effects"`
	Notes         string   `json:"notes"`
	OriginHost    string   `json:"origin_host"`
	OriginSession string   `json:"origin_session"`
	Created       string   `json:"created"`
	Updated       string   `json:"updated"`
	TestedOn      []Tested `json:"tested_on"`
	Status        string   `json:"status"`

	Dir string `json:"-"`
}

// Deps lists what a tool needs besides its own files.
type Deps struct {
	Python   []string `json:"python"`
	Npm      []string `json:"npm"`
	Programs []string `json:"programs"`
}

// Tested records that a tool worked on a host on a date (YYYY-MM-DD).
type Tested struct {
	Host string `json:"host"`
	Date string `json:"date"`
}

// FileSpec is one file or folder to copy into a tool: Src is an absolute
// local path, Dest a path relative to the tool folder (default: the base
// name of Src; "." copies a folder's contents into the tool folder itself).
type FileSpec struct {
	Src  string
	Dest string
}

// skipToolDirs are folders never copied into a tool.
var skipToolDirs = map[string]bool{".git": true, "node_modules": true, "__pycache__": true}

// ToolSave copies files into tools/<m.Name>/, writes tool.json and
// regenerates tools/INDEX.md. When the tool exists, empty fields of m keep
// their stored values, created/origin_host/origin_session are preserved, and
// files about to be overwritten with different content are saved under
// .prev/ first. tested appends this host and today to tested_on.
func ToolSave(env *core.Env, m Manifest, files []FileSpec, tested bool) (Manifest, CopyReport, error) {
	var rep CopyReport
	root, err := areaDir(env, toolsArea)
	if err != nil {
		return Manifest{}, rep, err
	}
	m.Name = strings.TrimSpace(m.Name)
	if err := checkName("tool", m.Name); err != nil {
		return Manifest{}, rep, err
	}
	if strings.EqualFold(m.Name, toolIndex) {
		return Manifest{}, rep, fmt.Errorf("invalid tool name %q: it is reserved for the index", m.Name)
	}
	toolDir, err := childPath(root, m.Name)
	if err != nil {
		return Manifest{}, rep, err
	}
	unlock, err := core.ShareLock(env, core.BankLock)
	if err != nil {
		return Manifest{}, rep, err
	}
	defer unlock()
	old, err := readManifest(toolDir)
	exists := err == nil
	if !exists && strings.TrimSpace(m.Description) == "" {
		return Manifest{}, rep, fmt.Errorf("the new tool %s needs a description", m.Name)
	}

	type job struct{ src, dst string }
	var jobs []job
	for _, f := range files {
		src, st, err := sourcePath(env, f.Src)
		if err != nil {
			return Manifest{}, rep, fmt.Errorf("cannot save the tool %s: %w", m.Name, err)
		}
		dst, err := toolDest(toolDir, src, f.Dest, st.IsDir())
		if err != nil {
			return Manifest{}, rep, fmt.Errorf("cannot save the tool %s: %w", m.Name, err)
		}
		jobs = append(jobs, job{src, dst})
	}

	if err := core.MkdirShare(toolDir); err != nil {
		return Manifest{}, rep, err
	}
	c := copier{
		skipDir: func(name string) bool { return skipToolDirs[name] },
		skip: func(dst string) bool {
			return dst == filepath.Join(toolDir, toolManifest) || dst == filepath.Join(toolDir, prevDir)
		},
		backup: func(dst string) (bool, error) {
			rel, err := filepath.Rel(toolDir, dst)
			if err != nil || !core.InsideDir(toolDir, dst) {
				return false, nil
			}
			if err := copyShareFile(dst, filepath.Join(toolDir, prevDir, rel)); err != nil {
				return false, fmt.Errorf("cannot keep the previous version of %s: %w", dst, err)
			}
			return true, nil
		},
		rep: &rep,
	}
	for _, j := range jobs {
		if err := c.copy(j.src, j.dst, true); err != nil {
			return Manifest{}, rep, fmt.Errorf("cannot save the tool %s: %w", m.Name, err)
		}
		rep.Items = append(rep.Items, j.dst)
	}

	if exists {
		m = mergeManifest(old, m)
	}
	today := core.FormatDate(env.Now())
	if m.Created == "" {
		m.Created = today
	}
	if m.OriginHost == "" {
		m.OriginHost = env.Host
	}
	if len(m.OS) == 0 {
		m.OS = []string{env.OS}
	}
	if m.Status == "" {
		m.Status = "reusable"
	}
	m.Updated = today
	if tested {
		m.TestedOn = append(m.TestedOn, Tested{Host: env.Host, Date: today})
	}
	m.TestedOn = uniqueTested(m.TestedOn)
	m.Description = singleLine(m.Description)
	normalizeManifest(&m)

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Manifest{}, rep, fmt.Errorf("cannot encode the manifest of %s: %w", m.Name, err)
	}
	if err := writeShareFile(filepath.Join(toolDir, toolManifest), append(data, '\n')); err != nil {
		return Manifest{}, rep, fmt.Errorf("cannot save the manifest of %s: %w", m.Name, err)
	}
	if err := writeToolIndex(root); err != nil {
		return Manifest{}, rep, err
	}
	m.Dir = toolDir
	return m, rep, nil
}

// toolDest resolves a FileSpec destination inside toolDir.
func toolDest(toolDir, src, dest string, srcIsDir bool) (string, error) {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		dest = core.ShareSafeName(filepath.Base(src))
	}
	slashed := strings.ReplaceAll(dest, `\`, "/")
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(dest) || filepath.VolumeName(dest) != "" {
		return "", fmt.Errorf("destination %q must be a path relative to the tool folder", dest)
	}
	clean := filepath.Clean(filepath.FromSlash(slashed))
	if clean == "." {
		if !srcIsDir {
			return "", fmt.Errorf("destination %q needs a file name for the file %s", dest, src)
		}
		return toolDir, nil
	}
	parts := strings.Split(filepath.ToSlash(clean), "/")
	for _, p := range parts {
		if p == ".." {
			return "", fmt.Errorf("destination %q leaves the tool folder", dest)
		}
		if err := core.ValidateName(p); err != nil {
			return "", fmt.Errorf("destination %q: %w", dest, err)
		}
	}
	if parts[0] == prevDir || (len(parts) == 1 && strings.EqualFold(parts[0], toolManifest)) {
		return "", fmt.Errorf("destination %q is reserved for claude-exchange", dest)
	}
	p := filepath.Join(toolDir, clean)
	if !core.InsideDir(toolDir, p) {
		return "", fmt.Errorf("destination %q leaves the tool folder", dest)
	}
	return p, nil
}

// mergeManifest fills the empty fields of m from old and keeps the fields
// that describe the tool's origin.
func mergeManifest(old, m Manifest) Manifest {
	str := func(n *string, o string) {
		if strings.TrimSpace(*n) == "" {
			*n = o
		}
	}
	list := func(n *[]string, o []string) {
		if len(*n) == 0 {
			*n = o
		}
	}
	str(&m.Description, old.Description)
	str(&m.Entry, old.Entry)
	str(&m.Language, old.Language)
	str(&m.Run, old.Run)
	list(&m.OS, old.OS)
	str(&m.Interpreter, old.Interpreter)
	list(&m.Deps.Python, old.Deps.Python)
	list(&m.Deps.Npm, old.Deps.Npm)
	list(&m.Deps.Programs, old.Deps.Programs)
	str(&m.Params, old.Params)
	str(&m.SideEffects, old.SideEffects)
	str(&m.Notes, old.Notes)
	str(&m.Status, old.Status)
	keep := func(n *string, o string) {
		if o != "" {
			*n = o
		}
	}
	keep(&m.OriginHost, old.OriginHost)
	keep(&m.OriginSession, old.OriginSession)
	keep(&m.Created, old.Created)
	m.TestedOn = append(append([]Tested(nil), old.TestedOn...), m.TestedOn...)
	return m
}

func uniqueTested(in []Tested) []Tested {
	seen := map[Tested]bool{}
	out := []Tested{}
	for _, t := range in {
		if t.Host == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// normalizeManifest turns nil lists into empty ones so tool.json always has
// the same shape.
func normalizeManifest(m *Manifest) {
	for _, l := range []*[]string{&m.OS, &m.Deps.Python, &m.Deps.Npm, &m.Deps.Programs} {
		if *l == nil {
			*l = []string{}
		}
	}
	if m.TestedOn == nil {
		m.TestedOn = []Tested{}
	}
}

// Tools lists the shared tools whose name, description or notes contain
// query (case-insensitive; empty matches all), sorted by name. A tool folder
// without a readable tool.json is listed with a description saying so.
func Tools(env *core.Env, query string) ([]Manifest, error) {
	root, err := areaDir(env, toolsArea)
	if err != nil {
		return nil, err
	}
	all, err := listTools(root)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []Manifest
	for _, m := range all {
		if q == "" || strings.Contains(strings.ToLower(m.Name+"\n"+m.Description+"\n"+m.Notes), q) {
			out = append(out, m)
		}
	}
	return out, nil
}

func listTools(root string) ([]Manifest, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list the shared tools in %s: %w", root, err)
	}
	var out []Manifest
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		m, err := readManifest(dir)
		if err != nil {
			m = Manifest{Description: fmt.Sprintf("(no usable %s: %v)", toolManifest, err)}
		}
		m.Name = e.Name()
		m.Dir = dir
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func readManifest(toolDir string) (Manifest, error) {
	var m Manifest
	path := filepath.Join(toolDir, toolManifest)
	data, err := core.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, fmt.Errorf("%s is missing: %w", path, err)
		}
		return m, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	return m, nil
}

func writeToolIndex(root string) error {
	tools, err := listTools(root)
	if err != nil {
		return err
	}
	var sb strings.Builder
	for _, m := range tools {
		var info []string
		if m.Language != "" {
			info = append(info, m.Language)
		}
		if len(m.OS) > 0 {
			info = append(info, strings.Join(m.OS, ", "))
		}
		fmt.Fprintf(&sb, "- **%s** (%s) — %s\n", m.Name, strings.Join(info, "; "), m.Description)
	}
	if err := writeIfChanged(filepath.Join(root, toolIndex), []byte(sb.String())); err != nil {
		return fmt.Errorf("cannot update the shared tools index: %w", err)
	}
	return nil
}
