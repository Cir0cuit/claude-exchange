package bank

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/frontmatter"
)

const (
	handoffArea = "handoffs"
	// ToAll addresses a handoff to every host.
	ToAll = "all"
	// StatusOpen and StatusDone are the handoff states.
	StatusOpen = "open"
	StatusDone = "done"
)

// Handoff is handoffs/<ID>.md: a brief for a session on another host.
// Created and Closed are RFC3339 times.
type Handoff struct {
	ID       string
	Title    string
	From     string
	To       string // a host name or "all"
	Created  string
	Status   string // open | done
	Closed   string
	ClosedBy string
	Body     string
	Path     string
}

// HandoffCreate writes a new open handoff from this host. Title is required;
// an empty To means "all".
func HandoffCreate(env *core.Env, h Handoff) (Handoff, error) {
	dir, err := areaDir(env, handoffArea)
	if err != nil {
		return Handoff{}, err
	}
	title := singleLine(h.Title)
	if title == "" {
		return Handoff{}, errors.New("a handoff needs a title")
	}
	to := strings.ToLower(strings.TrimSpace(h.To))
	if to == "" {
		to = ToAll
	}
	if to != ToAll && !core.ValidHost(to) {
		return Handoff{}, fmt.Errorf("%q is not a host name; use a host such as fedora, or %q", h.To, ToAll)
	}
	unlock, err := core.ShareLock(env, core.BankLock)
	if err != nil {
		return Handoff{}, err
	}
	defer unlock()
	now := env.Now().Local()
	base := now.Format("20060102-150405") + "-" + core.KebabSlug(title)
	id := base
	for n := 2; core.Exists(filepath.Join(dir, id+".md")); n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	out := Handoff{
		ID: id, Title: title, From: env.Host, To: to,
		Created: now.Format(time.RFC3339), Status: StatusOpen,
		Body: normalizeBody(h.Body), Path: filepath.Join(dir, id+".md"),
	}
	if err := writeHandoff(out); err != nil {
		return Handoff{}, err
	}
	return out, nil
}

// HandoffList lists handoffs newest first. status is "open", "done", or ""
// / "all" for both; forHost keeps handoffs addressed to that host or to
// "all" ("" or "all" keeps every handoff).
func HandoffList(env *core.Env, status, forHost string) ([]Handoff, error) {
	dir, err := areaDir(env, handoffArea)
	if err != nil {
		return nil, err
	}
	status = strings.ToLower(strings.TrimSpace(status))
	if status == ToAll {
		status = ""
	}
	if status != "" && status != StatusOpen && status != StatusDone {
		return nil, fmt.Errorf("handoff status %q is not open, done or all", status)
	}
	forHost = strings.ToLower(strings.TrimSpace(forHost))
	if forHost == ToAll {
		forHost = ""
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list the handoffs in %s: %w", dir, err)
	}
	var out []Handoff
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".md") || strings.HasPrefix(name, ".") {
			continue
		}
		h, err := readHandoff(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if status != "" && h.Status != status {
			continue
		}
		if forHost != "" && h.To != forHost && h.To != ToAll {
			continue
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// HandoffGet reads one handoff by id (with or without ".md").
func HandoffGet(env *core.Env, id string) (Handoff, error) {
	path, err := handoffPath(env, id)
	if err != nil {
		return Handoff{}, err
	}
	h, err := readHandoff(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Handoff{}, fmt.Errorf("there is no handoff %q; list them to see the ids", strings.TrimSuffix(id, ".md"))
	}
	return h, err
}

// HandoffClose marks a handoff done by this host and appends note under
// "## Outcome". Closing a handoff that is already done is refused.
func HandoffClose(env *core.Env, id, note string) (Handoff, error) {
	unlock, err := core.ShareLock(env, core.BankLock)
	if err != nil {
		return Handoff{}, err
	}
	defer unlock()
	h, err := HandoffGet(env, id)
	if err != nil {
		return Handoff{}, err
	}
	if h.Status == StatusDone {
		return Handoff{}, fmt.Errorf("the handoff %s was already closed by %s at %s", h.ID, h.ClosedBy, h.Closed)
	}
	note = strings.TrimSpace(strings.ReplaceAll(note, "\r\n", "\n"))
	if note == "" {
		note = "Closed by " + env.Host + " without a note."
	}
	h.Status = StatusDone
	h.Closed = env.Now().Local().Format(time.RFC3339)
	h.ClosedBy = env.Host
	body := strings.TrimRight(h.Body, "\n")
	if body != "" {
		body += "\n\n"
	}
	h.Body = body + "## Outcome\n\n" + note + "\n"
	if err := writeHandoff(h); err != nil {
		return Handoff{}, err
	}
	return h, nil
}

func handoffPath(env *core.Env, id string) (string, error) {
	dir, err := areaDir(env, handoffArea)
	if err != nil {
		return "", err
	}
	id = strings.TrimSuffix(strings.TrimSpace(id), ".md")
	if err := checkName("handoff", id); err != nil {
		return "", err
	}
	return childPath(dir, id+".md")
}

func readHandoff(path string) (Handoff, error) {
	data, err := core.ReadFile(path)
	if err != nil {
		return Handoff{}, err
	}
	f, body := frontmatter.Parse(string(data))
	return Handoff{
		ID:       strings.TrimSuffix(filepath.Base(path), ".md"),
		Title:    f.Get("title"),
		From:     f.Get("from"),
		To:       strings.ToLower(f.Get("to")),
		Created:  f.Get("created"),
		Status:   strings.ToLower(f.Get("status")),
		Closed:   f.Get("closed"),
		ClosedBy: f.Get("closed_by"),
		Body:     body,
		Path:     path,
	}, nil
}

func writeHandoff(h Handoff) error {
	fields := frontmatter.Fields{
		{Key: "title", Value: h.Title},
		{Key: "from", Value: h.From},
		{Key: "to", Value: h.To},
		{Key: "created", Value: h.Created},
		{Key: "status", Value: h.Status},
		{Key: "closed", Value: h.Closed},
		{Key: "closed_by", Value: h.ClosedBy},
	}
	if err := writeShareFile(h.Path, []byte(frontmatter.Render(fields, h.Body))); err != nil {
		return fmt.Errorf("cannot save the handoff %s: %w", h.ID, err)
	}
	return nil
}

func normalizeBody(s string) string {
	s = strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n \t")
	if s == "" {
		return ""
	}
	return s + "\n"
}
