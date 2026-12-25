package items

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core"
	"github.com/Cir0cuit/claude-exchange/internal/core/frontmatter"
	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
	"github.com/Cir0cuit/claude-exchange/internal/ours"
)

// side is one host's data: the live Claude dir for this host, the mirror
// for another host.
type side struct {
	env    *core.Env
	host   string
	dir    string // Claude dir or its mirror
	json   string // .claude.json or its filtered copy
	mirror bool   // file names are escaped with core.ShareSafeName
	cache  *hashCache
	shared core.SharedSettings // blocked words and tool sections
	unread *atomic.Bool        // set when something of a mirror could not be read; may be nil
}

// missed notes that something of a mirror could not be read and was left out.
func (s side) missed() {
	if s.unread != nil {
		s.unread.Store(true)
	}
}

// entry is one item as found on one side.
type entry struct {
	key       string
	localKey  string // key of the local counterpart when it is not key (memory)
	title     string
	path      string // absolute path of what holds it on this side
	localPath string // where it lives or would live on this host
	text      string // full content shown to the user
	hash      string // normalised hash used for comparison and decisions
	class     string
	note      string
	files     map[string]string // skill only: relative path → size:hash

	// Facts for sorting the differences. They never change key, hash, class
	// or note.
	val         any      // setting, MCP server, plugin: the parsed JSON value
	project     string   // MCP server: its project folder; "" for user scope
	installed   bool     // plugin: listed in installed_plugins.json
	projectOnly bool     // plugin: installed only for projects
	enabled     *bool    // plugin: its enabledPlugins value, nil when not listed
	version     string   // skill: its version as a dotted number, "" when unknown
	versionKind string   // skill: where version was read (versionFromFile, versionFromFrontmatter)
	installer   string   // skill: relative path of its own installer, "" when none
	refs        []string // skill: home folders its files name, as "user/folder"
	marks       []int    // skill: OS markers of its SKILL.md (markCounts); nil when not counted
	memType     string   // memory: metadata.type, else type
	memProject  string   // memory: the project folder it was found in
}

const notePaths = "host-specific paths inside"

func collect(s side, kind string) ([]entry, error) {
	switch kind {
	case KindClaudeMD:
		return claudeMDEntries(s)
	case KindSetting:
		return settingEntries(s)
	case KindSkill:
		return skillEntries(s)
	case KindAgent:
		return fileEntries(s, "agents", false)
	case KindCommand:
		return fileEntries(s, "commands", false)
	case KindRule:
		return fileEntries(s, "rules", false)
	case KindHookScript:
		return fileEntries(s, "hooks", true)
	case KindPlugin:
		return pluginEntries(s)
	case KindMarketplace:
		return marketplaceEntries(s)
	case KindMCP:
		return mcpEntries(s)
	}
	return nil, fmt.Errorf("unknown item kind %q", kind)
}

func (s side) unescape(name string) string {
	if s.mirror {
		return core.UnshareName(name)
	}
	return name
}

// readOptional reads a file; a missing file gives nil without error.
func readOptional(path string) ([]byte, error) {
	data, err := core.ReadFileShared(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	return data, nil
}

// readObject parses a JSON object file; a missing or empty file gives nil.
func readObject(path string) (*ojson.Object, error) {
	data, err := readOptional(path)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return nil, err
	}
	obj, err := ojson.ParseObject(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return obj, nil
}

// normText normalises text for comparison: LF line ends, no BOM, no trailing
// whitespace at the end.
func normText(s string) string {
	s = strings.TrimPrefix(strings.ReplaceAll(s, "\r\n", "\n"), "\ufeff")
	return strings.TrimRight(s, " \t\n")
}

func prettyJSON(v any) string {
	data, err := ojson.Marshal(v)
	if err != nil {
		return fmt.Sprint(ojson.ToGo(v))
	}
	return strings.TrimSuffix(string(data), "\n")
}

// canonHash hashes a JSON value independently of object key order.
func canonHash(v any) string {
	data, err := json.Marshal(ojson.ToGo(v))
	if err != nil {
		data, _ = ojson.MarshalCompact(v)
	}
	return core.HashBytes(data)
}

// driveRE matches a Windows drive path such as C:\ or d:/ that is not the
// tail of a URL scheme ("https://").
var driveRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9])[A-Za-z]:[\\/]`)

// unixAbsRE matches an absolute path into a well-known top-level folder of a
// Unix system that does not follow a word or a host name (so the path part
// of https://example.com/opt/x does not count).
var unixAbsRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9._~:/-])/(?:home|usr|root|opt|etc|mnt|media|var|tmp|srv|run|Users)/`)

// hasAbsPath reports whether s contains a home, system or drive path (DESIGN §4
// names /home/, /usr/, C:\ and C:/; /root/, /opt/, /etc/, /mnt/, /media/,
// /var/, /tmp/, /srv/, /run/ and other drive letters are just as
// OS-specific).
//
// It gives the answer of unixAbsRE and driveRE without running them: every
// match holds one of a few plain strings, so only the characters next to
// those are looked at. On a cold cache this is asked of every file of every
// skill, and the expressions took most of that time.
func hasAbsPath(s string) bool {
	return hasUnixAbs(s) || hasDrivePath(s)
}

// unixAbsDirs are the folders unixAbsRE knows, as they stand in a path.
var unixAbsDirs = []string{"/home/", "/usr/", "/root/", "/opt/", "/etc/", "/mnt/", "/media/", "/var/", "/tmp/", "/srv/", "/run/", "/Users/"}

// pathWordByte reports whether c can stand before the "/" of a path that is
// the tail of a longer word or address: [A-Za-z0-9._~:/-].
func pathWordByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return c == '.' || c == '_' || c == '~' || c == ':' || c == '/' || c == '-'
}

// hasUnixAbs is unixAbsRE.MatchString.
func hasUnixAbs(s string) bool {
	for _, dir := range unixAbsDirs {
		for from := 0; from < len(s); {
			i := strings.Index(s[from:], dir)
			if i < 0 {
				break
			}
			i += from
			if i == 0 || !pathWordByte(s[i-1]) {
				return true
			}
			from = i + 1
		}
	}
	return false
}

// hasDrivePath is driveRE.MatchString.
func hasDrivePath(s string) bool {
	for from := 1; from < len(s)-1; {
		i := strings.IndexByte(s[from:], ':')
		if i < 0 {
			break
		}
		i += from
		from = i + 1
		if i+1 >= len(s) || s[i+1] != '\\' && s[i+1] != '/' {
			continue
		}
		letter := s[i-1]
		if !(letter >= 'a' && letter <= 'z' || letter >= 'A' && letter <= 'Z') {
			continue
		}
		if i == 1 {
			return true
		}
		before := s[i-2]
		if !(before >= 'a' && before <= 'z' || before >= 'A' && before <= 'Z' || before >= '0' && before <= '9') {
			return true
		}
	}
	return false
}

// jsonHasAbsPath looks for absolute paths in the strings of a JSON value
// (keys included), so escaped backslashes do not hide C:\ paths.
func jsonHasAbsPath(v any) bool {
	switch t := v.(type) {
	case string:
		return hasAbsPath(t)
	case []any:
		for _, x := range t {
			if jsonHasAbsPath(x) {
				return true
			}
		}
	case *ojson.Object:
		for _, k := range t.Keys() {
			x, _ := t.Get(k)
			if hasAbsPath(k) || jsonHasAbsPath(x) {
				return true
			}
		}
	}
	return false
}

// firstLine shortens a description to one line for a title.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return core.Truncate(s, 160)
}

// toolSections are the headings of CLAUDE.md sections that a tool writes,
// besides those in exchange.json.
var toolSections = []string{"graphify"}

// toolSection reports whether a CLAUDE.md section with this normalised
// heading is written by a tool. In exchange.json the heading may be written
// with its # signs.
func (s side) toolSection(title string) bool {
	for _, list := range [][]string{toolSections, s.shared.ToolSections} {
		for _, h := range list {
			if strings.EqualFold(normaliseHeading(strings.TrimLeft(h, "# ")), title) {
				return true
			}
		}
	}
	return false
}

func claudeMDEntries(s side) ([]entry, error) {
	path := filepath.Join(s.dir, "CLAUDE.md")
	data, err := readOptional(path)
	if err != nil || data == nil {
		return nil, err
	}
	var out []entry
	for _, sec := range splitClaudeMD(string(data)) {
		e := entry{
			key:       sec.key,
			title:     sec.title,
			path:      path,
			localPath: filepath.Join(s.env.ClaudeDir, "CLAUDE.md"),
			text:      sec.text,
			hash:      core.HashString(sec.body),
		}
		if s.toolSection(sec.title) {
			e.class = ClassToolInjected
		}
		if hasAbsPath(sec.body) {
			e.note = notePaths
		}
		out = append(out, e)
	}
	return out, nil
}

var splitSettings = map[string]bool{"env": true, "enabledPlugins": true, "extraKnownMarketplaces": true, "skillOverrides": true}

var osSpecificSettings = map[string]bool{"statusLine": true, "permissions": true, "autoUpdatesChannel": true, "skipAutoPermissionPrompt": true}

func settingEntries(s side) ([]entry, error) {
	path := filepath.Join(s.dir, "settings.json")
	obj, err := readObject(path)
	if err != nil || obj == nil {
		return nil, err
	}
	var out []entry
	seen := map[string]bool{}
	add := func(key string, v any, class string) {
		if seen[key] {
			return
		}
		seen[key] = true
		e := entry{
			key:       key,
			title:     key,
			path:      path,
			localPath: filepath.Join(s.env.ClaudeDir, "settings.json"),
			text:      prettyJSON(v),
			hash:      canonHash(v),
			class:     class,
			val:       v,
		}
		abs := jsonHasAbsPath(v)
		if abs {
			e.note = notePaths
		}
		top, _, _ := strings.Cut(key, ".")
		switch {
		case s.shared.IsBlocked(key):
			e.class = ClassBanned
		case e.class != "":
		case top == "hooks" || osSpecificSettings[top] || abs:
			e.class = ClassOSSpecific
		}
		out = append(out, e)
	}
	for _, k := range obj.Keys() {
		v, _ := obj.Get(k)
		member, isObj := v.(*ojson.Object)
		switch {
		case splitSettings[k] && isObj:
			for _, m := range member.Keys() {
				mv, _ := member.Get(m)
				key := k + "." + m
				add(key, mv, "")
				if twin := twinID(KindSetting + ":" + key); twin != "" && out[len(out)-1].key == key {
					last := &out[len(out)-1]
					last.note = joinNotes(last.note, "same change as "+twin+"; a decision on one records both")
				}
			}
		case k == "hooks" && isObj:
			for _, event := range member.Keys() {
				ev, _ := member.Get(event)
				list, ok := ev.([]any)
				if !ok {
					add("hooks."+event, ev, "")
					continue
				}
				for _, hook := range list {
					class := ""
					if isOwnHook(hook, s.env.Programs()) {
						class = ClassToolInjected
					}
					add("hooks."+event+"."+canonHash(hook)[:8], hook, class)
				}
			}
		default:
			add(k, v, "")
		}
	}
	return out, nil
}

// isOwnHook recognises the session hooks that claude-exchange install adds on
// every host. known are the paths of the program on this one.
func isOwnHook(v any, known []string) bool {
	group, _ := v.(*ojson.Object)
	hooks := group.Array("hooks")
	for _, h := range hooks {
		if hook, _ := h.(*ojson.Object); !ours.HookCommand(hook.String("command"), known...) {
			return false
		}
	}
	return len(hooks) > 0
}

func skillEntries(s side) ([]entry, error) {
	root := filepath.Join(s.dir, "skills")
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list %s: %w", root, err)
	}
	type job struct {
		name, dir string
		e         entry
		err       error
		skip      bool
	}
	var jobs []*job
	for _, de := range ents {
		name := s.unescape(de.Name())
		if name == "synced" || strings.HasPrefix(name, ".") { // .trash and the like
			continue
		}
		jobs = append(jobs, &job{name: name, dir: filepath.Join(root, de.Name())})
	}
	// The skills are read side by side: on a cold cache every file of every
	// skill is read and searched, and a session start must not wait for
	// that one file after the other. The entries keep the order of the
	// folder.
	sem := make(chan struct{}, skillWorkers)
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(j *job) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					j.err = fmt.Errorf("cannot read the skill %s: %v", j.name, r)
				}
			}()
			// Follows a symlinked skill directory, as the mirror does.
			if fi, err := os.Stat(j.dir); err != nil || !fi.IsDir() {
				j.skip = true
				return
			}
			j.e, j.err = skillEntry(s, j.name, j.dir)
		}(j)
	}
	wg.Wait()
	var out []entry
	for _, j := range jobs {
		switch {
		case j.skip:
		case j.err != nil && s.mirror:
			s.missed()
		case j.err != nil:
			return nil, j.err
		default:
			out = append(out, j.e)
		}
	}
	return out, nil
}

// skillWorkers is how many skills are read at the same time.
const skillWorkers = 8

func skillEntry(s side, name, dir string) (entry, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return entry{}, fmt.Errorf("cannot resolve %s: %w", dir, err)
	}
	cache := s.cache
	if cache == nil {
		cache = &hashCache{old: map[string]cachedFile{}, used: map[string]cachedFile{}}
	}
	files := map[string]string{}
	var lines, runtime, refs, versionFiles, installers []string
	var marks []int
	abs := false
	for _, f := range walkFiles(s, resolved) {
		if where, ok := runtimeData(f.rel); ok {
			if !contains(runtime, where) {
				runtime = append(runtime, where)
			}
			continue
		}
		sum, fileAbs, fileRefs, ok := cache.fileSum(f.abs)
		if !ok {
			continue
		}
		files[f.rel] = sum
		lines = append(lines, f.rel+"\x00"+sum)
		abs = abs || fileAbs
		if f.rel == skillFile {
			marks = cache.marks(f.abs)
		}
		for _, r := range fileRefs {
			if !contains(refs, r) {
				refs = append(refs, r)
			}
		}
		switch {
		case isInstaller(f.rel):
			installers = append(installers, f.rel)
		case !strings.Contains(f.rel, "/") && versionFileRE.MatchString(f.rel):
			versionFiles = append(versionFiles, f.abs)
		}
	}
	sort.Strings(lines)
	sort.Strings(refs)
	e := entry{
		key:       name,
		title:     name,
		path:      dir,
		localPath: filepath.Join(s.env.ClaudeDir, "skills", name),
		hash:      core.HashString(strings.Join(lines, "\n")),
		files:     files,
		refs:      refs,
		installer: pickInstaller(s.env.OS, installers),
	}
	e.version, e.versionKind = versionFromFiles(versionFiles)
	if data, err := core.ReadFile(filepath.Join(dir, skillFile)); err == nil {
		e.text = normText(string(data))
		e.marks = marks
		fm, _ := frontmatter.Parse(e.text)
		if d := fm.Get("description"); d != "" {
			e.title = firstLine(d)
		}
		if e.version == "" {
			if v := dottedNumber(firstNonEmpty(fm.Get("version"), fm.Get("metadata.version"))); v != "" {
				e.version, e.versionKind = v, versionFromFrontmatter
			}
		}
		if s.shared.IsBlocked(fm.Get("name")) {
			e.class = ClassBanned
		}
	} else {
		e.text = "(no SKILL.md)"
	}
	switch {
	case s.shared.IsBlocked(name):
		e.class = ClassBanned
	case e.class == "" && slices.Contains(ours.Names, name) && ours.Skill(e.text):
		e.class = ClassToolInjected
		e.note = "installed by claude-exchange itself"
	}
	if abs {
		e.note = joinNotes(e.note, "files mention C:\\, C:/ or /home/ paths")
	}
	if len(runtime) > 0 {
		sort.Strings(runtime)
		const show = 3
		list := strings.Join(runtime[:min(show, len(runtime))], ", ")
		if len(runtime) > show {
			list += fmt.Sprintf(" (+%d more)", len(runtime)-show)
		}
		e.note = joinNotes(e.note, "working data not compared: "+list)
	}
	return e, nil
}

// versionFromFiles reads a skill's version from its version files (root
// files named like ".tool_version" or "VERSION"): the first one, by path,
// whose first line is a dotted number.
func versionFromFiles(paths []string) (version, kind string) {
	sort.Strings(paths)
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil || st.Size() > 4096 {
			continue
		}
		data, err := core.ReadFile(p)
		if err != nil {
			continue
		}
		line, _, _ := strings.Cut(normText(string(data)), "\n")
		if v := dottedNumber(line); v != "" {
			return v, versionFromFile
		}
	}
	return "", ""
}

// isInstaller reports whether rel (slash-separated, inside a skill) is the
// skill's own installer: install.* in the skill root or in scripts/, unless
// its ending says it is a text to read (install.md) and not a program.
func isInstaller(rel string) bool {
	name := strings.ToLower(strings.TrimPrefix(rel, "scripts/"))
	if strings.Contains(name, "/") || !strings.HasPrefix(name, "install.") || len(name) == len("install.") {
		return false
	}
	for _, ext := range []string{".md", ".txt", ".rst", ".adoc", ".html", ".pdf"} {
		if strings.HasSuffix(name, ext) {
			return false
		}
	}
	return true
}

// pickInstaller chooses the installer to name for this host: one that can run
// here before one written for the other OS, the skill root before scripts/,
// then by name.
func pickInstaller(selfOS string, rels []string) string {
	if len(rels) == 0 {
		return ""
	}
	rank := func(rel string) int {
		l := strings.ToLower(rel)
		foreign := strings.HasSuffix(l, ".sh")
		if selfOS != osWindows {
			foreign = false
			for _, ext := range []string{".ps1", ".psm1", ".bat", ".cmd", ".exe"} {
				foreign = foreign || strings.HasSuffix(l, ext)
			}
		}
		r := 0
		if foreign {
			r += 2
		}
		if strings.Contains(rel, "/") {
			r++
		}
		return r
	}
	sorted := append([]string(nil), rels...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if ri, rj := rank(sorted[i]), rank(sorted[j]); ri != rj {
			return ri < rj
		}
		return sorted[i] < sorted[j]
	})
	return sorted[0]
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// runtimeDirs and runtimeSuffixes name what a skill writes while it runs
// (state, caches, logs, backups); it changes on every use and says nothing
// about the skill itself.
var (
	runtimeDirs     = map[string]bool{"state": true, "cache": true, ".cache": true, "logs": true, "log": true, "backup": true, "backups": true, "temp": true}
	runtimeSuffixes = []string{".log", ".jsonl", ".backup", ".orig"}
)

// runtimeData reports whether rel (slash-separated, inside a skill) is
// working data, and the folder or file to name for it.
func runtimeData(rel string) (string, bool) {
	parts := strings.Split(rel, "/")
	for i, p := range parts[:len(parts)-1] {
		l := strings.ToLower(p)
		if runtimeDirs[l] || strings.HasPrefix(l, "tmp") {
			return strings.Join(parts[:i+1], "/") + "/", true
		}
	}
	name := strings.ToLower(parts[len(parts)-1])
	if strings.Contains(name, ".bak") {
		return rel, true
	}
	for _, suf := range runtimeSuffixes {
		if strings.HasSuffix(name, suf) {
			return rel, true
		}
	}
	return "", false
}

type fileRef struct{ rel, abs string }

// walkFiles lists the regular files under root with slash-separated relative
// paths (unescaped on the mirror), skipping what the mirror never copies.
func walkFiles(s side, root string) []fileRef {
	var out []fileRef
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			s.missed()
			if d != nil && d.IsDir() && path != root {
				return fs.SkipDir
			}
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (name == "node_modules" || name == "__pycache__" || name == ".git") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || skipFile(name) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if s.mirror {
			rel = unescapeRel(rel)
		}
		out = append(out, fileRef{rel: rel, abs: path})
		return nil
	})
	return out
}

func skipFile(name string) bool {
	for _, ext := range []string{".lock", ".key", ".tmp", ".sock"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

func unescapeRel(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = core.UnshareName(p)
	}
	return strings.Join(parts, "/")
}

// fileEntries lists the files of agents/, commands/, rules/ or hooks/.
func fileEntries(s side, sub string, hookScripts bool) ([]entry, error) {
	root := filepath.Join(s.dir, sub)
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			s.missed()
		}
		return nil, nil
	}
	var out []entry
	for _, f := range walkFiles(s, root) {
		data, err := core.ReadFile(f.abs)
		if err != nil {
			if s.mirror {
				s.missed()
				continue
			}
			return nil, fmt.Errorf("cannot read %s: %w", f.abs, err)
		}
		e := entry{
			key:       f.rel,
			title:     f.rel,
			path:      f.abs,
			localPath: filepath.Join(s.env.ClaudeDir, sub, filepath.FromSlash(f.rel)),
		}
		if isBinary(data) {
			e.text = fmt.Sprintf("(binary file, %s)", core.HumanSize(int64(len(data))))
			e.hash = core.HashBytes(data)
		} else {
			e.text = normText(string(data))
			e.hash = core.HashString(e.text)
			if strings.HasSuffix(f.rel, ".md") {
				fm, _ := frontmatter.Parse(e.text)
				if d := fm.Get("description"); d != "" {
					e.title = firstLine(d)
				}
			}
			if hasAbsPath(e.text) {
				e.note = notePaths
			}
		}
		if hookScripts {
			e.class = ClassOSSpecific
		}
		out = append(out, e)
	}
	return out, nil
}

func isBinary(data []byte) bool {
	head := data[:min(len(data), 8000)]
	return bytes.IndexByte(head, 0) >= 0 || !utf8.Valid(data)
}

// pluginsMap returns the id → installation(s) map of installed_plugins.json,
// accepting both {"version":N,"plugins":{…}} and a bare id map.
func pluginsMap(obj *ojson.Object) *ojson.Object {
	if obj == nil {
		return nil
	}
	if p := obj.Object("plugins"); p != nil {
		return p
	}
	out := ojson.NewObject()
	for _, k := range obj.Keys() {
		v, _ := obj.Get(k)
		switch v.(type) {
		case *ojson.Object, []any:
			out.Set(k, v)
		}
	}
	return out
}

func pluginEntries(s side) ([]entry, error) {
	path := filepath.Join(s.dir, "plugins", "installed_plugins.json")
	inst, err := readObject(path)
	if err != nil {
		return nil, err
	}
	settings, err := readObject(filepath.Join(s.dir, "settings.json"))
	if err != nil {
		return nil, err
	}
	installed := pluginsMap(inst)
	var enabled *ojson.Object
	if settings != nil {
		enabled = settings.Object("enabledPlugins")
	}
	var out []entry
	for _, id := range unionKeys(installed, enabled) {
		def := ojson.NewObject()
		proj := ojson.NewObject()
		if v, ok := getOK(enabled, id); ok {
			def.Set("enabled", v)
			proj.Set("enabled", v)
		}
		projectOnly := false
		if v, ok := getOK(installed, id); ok {
			def.Set("installed", v)
			scopes := installScopes(v)
			proj.Set("scopes", scopes)
			projectOnly = len(scopes) == 0 && !proj.Has("enabled")
		}
		e := entry{
			key:       id,
			title:     id,
			path:      path,
			localPath: filepath.Join(s.env.ClaudeDir, "plugins", "installed_plugins.json"),
			text:      prettyJSON(def),
			// Install paths, dates and commits differ on every host; what
			// matters is whether it is installed (in which scopes) and enabled.
			hash: canonHash(proj),
			val:  def,
		}
		_, isInstalled := getOK(installed, id)
		e.installed = isInstalled
		e.projectOnly = projectOnly
		if v, ok := getOK(enabled, id); ok {
			if b, isBool := v.(bool); isBool {
				e.enabled = &b
			}
		}
		switch {
		case s.shared.IsBlocked(id):
			e.class = ClassBanned
		case projectOnly:
			e.class = ClassOSSpecific
			e.note = "installed only for projects there"
		case !isInstalled && def.Has("enabled") && isFalse(def):
			e.class = ClassOSSpecific
			e.note = "only listed as disabled there, not installed; nothing to merge"
		}
		out = append(out, e)
	}
	return out, nil
}

func isFalse(def *ojson.Object) bool {
	v, _ := def.Get("enabled")
	b, ok := v.(bool)
	return ok && !b
}

// installScopes lists the scopes a plugin is installed in, leaving out
// installations bound to a project path, which only exist on that host.
func installScopes(v any) []any {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	set := map[string]bool{}
	for _, x := range list {
		scope := "user"
		if o, ok := x.(*ojson.Object); ok {
			if o.Has("projectPath") {
				continue
			}
			if o.String("scope") != "" {
				scope = o.String("scope")
			}
		}
		set[scope] = true
	}
	scopes := make([]string, 0, len(set))
	for sc := range set {
		scopes = append(scopes, sc)
	}
	sort.Strings(scopes)
	out := make([]any, len(scopes))
	for i, sc := range scopes {
		out[i] = sc
	}
	return out
}

func marketplaceEntries(s side) ([]entry, error) {
	path := filepath.Join(s.dir, "plugins", "known_marketplaces.json")
	known, err := readObject(path)
	if err != nil {
		return nil, err
	}
	settings, err := readObject(filepath.Join(s.dir, "settings.json"))
	if err != nil {
		return nil, err
	}
	var extra *ojson.Object
	if settings != nil {
		extra = settings.Object("extraKnownMarketplaces")
	}
	var out []entry
	for _, name := range unionKeys(known, extra) {
		def := ojson.NewObject()
		proj := ojson.NewObject()
		if v, ok := getOK(known, name); ok {
			def.Set("known_marketplaces", v)
			proj.Set("known", withoutKeys(v, "installLocation", "lastUpdated"))
		}
		if v, ok := getOK(extra, name); ok {
			def.Set("extraKnownMarketplaces", v)
			proj.Set("settings", v)
		}
		e := entry{
			key:       name,
			title:     name,
			path:      path,
			localPath: filepath.Join(s.env.ClaudeDir, "plugins", "known_marketplaces.json"),
			text:      prettyJSON(def),
			hash:      canonHash(proj),
		}
		if s.shared.IsBlocked(name) {
			e.class = ClassBanned
		}
		out = append(out, e)
	}
	return out, nil
}

func mcpEntries(s side) ([]entry, error) {
	obj, err := readObject(s.json)
	if err != nil || obj == nil {
		return nil, err
	}
	var out []entry
	seen := map[string]bool{}
	add := func(key, title string, def any, note, project string) {
		if seen[key] {
			return
		}
		seen[key] = true
		e := entry{
			key:       key,
			title:     title,
			path:      s.json,
			localPath: s.env.ClaudeJSON,
			text:      prettyJSON(def),
			hash:      canonHash(def),
			note:      note,
			val:       def,
			project:   project,
		}
		switch {
		case project != "" && s.mirror && !dirExists(project):
			e.class = ClassOSSpecific
			e.note = joinNotes(e.note, "its project folder does not exist on this host")
		case jsonHasAbsPath(def):
			e.class = ClassOSSpecific
			e.note = joinNotes(e.note, notePaths)
		case runsWindowsPrograms(def):
			e.class = ClassOSSpecific
			e.note = joinNotes(e.note, "runs Windows programs (cmd /c, PowerShell, .exe, .cmd or .ps1)")
		}
		out = append(out, e)
	}
	if servers := obj.Object("mcpServers"); servers != nil {
		for _, name := range servers.Keys() {
			def, _ := servers.Get(name)
			add(name, name, def, "", "")
		}
	}
	if projects := obj.Object("projects"); projects != nil {
		for _, p := range projects.Keys() {
			servers := projects.Object(p).Object("mcpServers")
			if servers == nil {
				continue
			}
			for _, name := range servers.Keys() {
				def, _ := servers.Get(name)
				add(core.Slug(p)+"/"+name, name+" in "+p, def, "project scope", p)
			}
		}
	}
	for i := range out {
		if def, _ := out[i].val.(*ojson.Object); slices.Contains(ours.Names, out[i].key) && ours.Entry(out[i].key, def, s.env.Programs()...) {
			out[i].class = ClassToolInjected
			out[i].note = joinNotes("registered by claude-exchange install", out[i].note)
		}
	}
	return out, nil
}

func dirExists(path string) bool {
	st, err := os.Stat(filepath.FromSlash(path))
	return err == nil && st.IsDir()
}

func getOK(o *ojson.Object, key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	return o.Get(key)
}

func unionKeys(objs ...*ojson.Object) []string {
	var keys []string
	seen := map[string]bool{}
	for _, o := range objs {
		if o == nil {
			continue
		}
		for _, k := range o.Keys() {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	return keys
}

func withoutKeys(v any, drop ...string) any {
	o, ok := v.(*ojson.Object)
	if !ok {
		return v
	}
	out := ojson.NewObject()
	for _, k := range o.Keys() {
		if !contains(drop, k) {
			x, _ := o.Get(k)
			out.Set(k, x)
		}
	}
	return out
}

// memoryEntries lists the memory files of a source host (projects/*/memory/
// *.md except MEMORY.md) modified after since.
func memoryEntries(s side, since time.Time) []entry {
	root := filepath.Join(s.dir, "projects")
	projects, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []entry
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		memDir := filepath.Join(root, p.Name(), "memory")
		files, err := os.ReadDir(memDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			name := s.unescape(f.Name())
			if f.IsDir() || !strings.HasSuffix(name, ".md") || name == "MEMORY.md" {
				continue
			}
			info, err := f.Info()
			if err != nil || !info.ModTime().After(since) {
				continue
			}
			path := filepath.Join(memDir, f.Name())
			data, err := core.ReadFile(path)
			if err != nil {
				continue
			}
			stem := strings.TrimSuffix(name, ".md")
			e := memoryEntry(s.env, stem, path, string(data))
			e.memProject = s.unescape(p.Name())
			e.key = e.memProject + "/" + stem
			e.localKey = stem
			out = append(out, e)
		}
	}
	return out
}

// bankEntries lists the shared memory bank, the local counterpart of memory
// items.
func bankEntries(env *core.Env) []entry {
	dir := env.SharePath("memory")
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []entry
	for _, f := range files {
		name := core.UnshareName(f.Name())
		if f.IsDir() || !strings.HasSuffix(name, ".md") || name == "MEMORY.md" {
			continue
		}
		path := filepath.Join(dir, f.Name())
		data, err := core.ReadFile(path)
		if err != nil {
			continue
		}
		e := memoryEntry(env, strings.TrimSuffix(name, ".md"), path, string(data))
		out = append(out, e)
	}
	return out
}

// memoryEntry builds an entry whose hash covers the body only, because the
// bank's copy carries its own frontmatter (origin host, dates).
func memoryEntry(env *core.Env, stem, path, content string) entry {
	text := normText(content)
	fm, body := frontmatter.Parse(text)
	title := firstLine(fm.Get("description"))
	if title == "" {
		title = stem
	}
	return entry{
		key:       stem,
		title:     title,
		path:      path,
		localPath: env.SharePath("memory", core.ShareSafeName(stem+".md")),
		text:      text,
		hash:      core.HashString(normText(body)),
		memType:   firstNonEmpty(fm.Get("metadata.type"), fm.Get("type")),
	}
}
