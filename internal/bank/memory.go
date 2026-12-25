package bank

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/frontmatter"
)

// memoryTypes are the allowed values of a memory's metadata.type.
var memoryTypes = []string{"user", "feedback", "project", "reference"}

const (
	memoryArea  = "memory"
	memoryIndex = "MEMORY.md"
	trashDir    = ".trash"
	defaultType = "reference"
)

// Memory is one file of the shared memory bank, memory/<Name>.md.
type Memory struct {
	Name        string
	Description string
	Type        string
	Body        string
	OriginHost  string    // the host that wrote the current version
	Created     string    // YYYY-MM-DD, kept when the memory is replaced
	Updated     string    // YYYY-MM-DD
	Path        string    // absolute path on this host
	Modified    time.Time // file mtime
}

// Remember creates or replaces memory/<m.Name>.md and regenerates
// memory/MEMORY.md. Name, Description and Body are required; an empty Type
// keeps the previous type, or is "reference" for a new memory.
func Remember(env *core.Env, m Memory) (Memory, error) {
	dir, err := areaDir(env, memoryArea)
	if err != nil {
		return Memory{}, err
	}
	m.Name = strings.TrimSuffix(strings.TrimSpace(m.Name), ".md")
	if err := checkMemoryName(m.Name); err != nil {
		return Memory{}, err
	}
	m.Description = singleLine(m.Description)
	if m.Description == "" {
		return Memory{}, errors.New("a memory needs a one-line description")
	}
	m.Body = strings.TrimRight(strings.ReplaceAll(m.Body, "\r\n", "\n"), "\n \t")
	if strings.TrimSpace(m.Body) == "" {
		return Memory{}, errors.New("a memory needs a body")
	}
	m.Body += "\n"
	path, err := childPath(dir, m.Name+".md")
	if err != nil {
		return Memory{}, err
	}

	unlock, err := core.ShareLock(env, core.BankLock)
	if err != nil {
		return Memory{}, err
	}
	defer unlock()
	old, err := readMemory(path)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Memory{}, err
	}
	m.Type = strings.ToLower(strings.TrimSpace(m.Type))
	if m.Type == "" {
		m.Type = defaultType
		if exists && slices.Contains(memoryTypes, old.Type) {
			m.Type = old.Type
		}
	}
	if !slices.Contains(memoryTypes, m.Type) {
		return Memory{}, fmt.Errorf("memory type %q is not one of %s", m.Type, strings.Join(memoryTypes, ", "))
	}
	today := core.FormatDate(env.Now())
	m.Created, m.Updated, m.OriginHost = today, today, env.Host
	if exists && old.Created != "" {
		m.Created = old.Created
	}

	fields := frontmatter.Fields{
		{Key: "name", Value: m.Name},
		{Key: "description", Value: m.Description},
		{Key: "metadata", Sub: frontmatter.Fields{
			{Key: "type", Value: m.Type},
			{Key: "origin_host", Value: m.OriginHost},
			{Key: "created", Value: m.Created},
			{Key: "updated", Value: m.Updated},
		}},
	}
	if err := writeShareFile(path, []byte(frontmatter.Render(fields, m.Body))); err != nil {
		return Memory{}, fmt.Errorf("cannot save the memory %s: %w", m.Name, err)
	}
	if err := writeMemoryIndex(dir); err != nil {
		return Memory{}, err
	}
	m.Path = path
	if st, err := os.Stat(path); err == nil {
		m.Modified = st.ModTime()
	}
	return m, nil
}

// Forget moves memory/<name>.md to memory/.trash/ and regenerates the index.
func Forget(env *core.Env, name string) error {
	dir, err := areaDir(env, memoryArea)
	if err != nil {
		return err
	}
	name = strings.TrimSuffix(strings.TrimSpace(name), ".md")
	if err := checkMemoryName(name); err != nil {
		return err
	}
	path, err := childPath(dir, name+".md")
	if err != nil {
		return err
	}
	unlock, err := core.ShareLock(env, core.BankLock)
	if err != nil {
		return err
	}
	defer unlock()
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("there is no shared memory named %q", name)
	}
	trash := filepath.Join(dir, trashDir)
	if err := core.MkdirShare(trash); err != nil {
		return err
	}
	dst := filepath.Join(trash, name+".md")
	if core.Exists(dst) {
		dst = filepath.Join(trash, name+"."+env.Now().Local().Format("20060102-150405")+".md")
	}
	if err := os.Rename(path, dst); err != nil {
		return fmt.Errorf("cannot move the memory %s to %s: %w", name, trash, err)
	}
	return writeMemoryIndex(dir)
}

// Memories lists the shared memories sorted by name. A missing memory folder
// is an empty bank.
func Memories(env *core.Env) ([]Memory, error) {
	dir, err := areaDir(env, memoryArea)
	if err != nil {
		return nil, err
	}
	return listMemories(dir)
}

func listMemories(dir string) ([]Memory, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list the shared memory folder %s: %w", dir, err)
	}
	var out []Memory
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".md") || name == memoryIndex || strings.HasPrefix(name, ".") {
			continue
		}
		m, err := readMemory(filepath.Join(dir, name))
		if err != nil {
			continue // vanished or unreadable: leave it out of the list
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// readMemory parses one memory file. The name always comes from the file
// name, which is what the index links to.
func readMemory(path string) (Memory, error) {
	data, err := core.ReadFile(path)
	if err != nil {
		return Memory{}, err
	}
	fields, body := frontmatter.Parse(string(data))
	typ := fields.Get("metadata.type")
	if typ == "" {
		typ = fields.Get("type")
	}
	m := Memory{
		Name:        strings.TrimSuffix(filepath.Base(path), ".md"),
		Description: singleLine(fields.Get("description")),
		Type:        typ,
		Body:        body,
		OriginHost:  fields.Get("metadata.origin_host"),
		Created:     fields.Get("metadata.created"),
		Updated:     fields.Get("metadata.updated"),
		Path:        path,
	}
	if st, err := os.Stat(path); err == nil {
		m.Modified = st.ModTime()
	}
	return m, nil
}

func writeMemoryIndex(dir string) error {
	mems, err := listMemories(dir)
	if err != nil {
		return err
	}
	var sb strings.Builder
	for _, m := range mems {
		fmt.Fprintf(&sb, "- [%s](%s.md) — %s\n", m.Name, m.Name, m.Description)
	}
	if err := writeIfChanged(filepath.Join(dir, memoryIndex), []byte(sb.String())); err != nil {
		return fmt.Errorf("cannot update the shared memory index: %w", err)
	}
	return nil
}

func checkMemoryName(name string) error {
	if err := checkName("memory", name); err != nil {
		return err
	}
	if strings.EqualFold(name, strings.TrimSuffix(memoryIndex, ".md")) {
		return fmt.Errorf("invalid memory name %q: it is reserved for the index", name)
	}
	return nil
}
