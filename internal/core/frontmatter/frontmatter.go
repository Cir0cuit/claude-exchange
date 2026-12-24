// Package frontmatter reads and writes the small YAML header used by Claude's
// memory files, skills, agents and claude-exchange handoffs:
//
//	---
//	name: x
//	description: one line
//	metadata:
//	  type: feedback
//	---
//	body
//
// Only what those files use is supported: "key: value" lines, one level of
// nested "key:" maps, block scalars ("key: >" / "key: |") and simple "- item"
// lists (kept as a comma-separated value). It is not a YAML parser.
package frontmatter

import (
	"strings"
)

// Field is one frontmatter entry. A field with Sub set is a nested map and
// its Value is empty.
type Field struct {
	Key   string
	Value string
	Sub   Fields
}

// Fields is an ordered list of fields.
type Fields []Field

// Get returns the value of key; "parent.child" reaches into a nested map.
func (f Fields) Get(key string) string {
	v, _ := f.Lookup(key)
	return v
}

// Lookup is Get that also reports whether the key exists.
func (f Fields) Lookup(key string) (string, bool) {
	parent, child, nested := strings.Cut(key, ".")
	for _, fld := range f {
		if fld.Key != parent {
			continue
		}
		if !nested {
			return fld.Value, true
		}
		return fld.Sub.Lookup(child)
	}
	return "", false
}

// Set stores value under key, keeping the position of an existing key;
// "parent.child" creates or updates a nested map entry.
func (f *Fields) Set(key, value string) {
	parent, child, nested := strings.Cut(key, ".")
	for i := range *f {
		fld := &(*f)[i]
		if fld.Key != parent {
			continue
		}
		if nested {
			fld.Value = ""
			fld.Sub.Set(child, value)
		} else {
			fld.Value = value
			fld.Sub = nil
		}
		return
	}
	if nested {
		var sub Fields
		sub.Set(child, value)
		*f = append(*f, Field{Key: parent, Sub: sub})
		return
	}
	*f = append(*f, Field{Key: key, Value: value})
}

// Delete removes key ("parent.child" for a nested entry).
func (f *Fields) Delete(key string) {
	parent, child, nested := strings.Cut(key, ".")
	for i := range *f {
		if (*f)[i].Key != parent {
			continue
		}
		if nested {
			(*f)[i].Sub.Delete(child)
			return
		}
		*f = append((*f)[:i], (*f)[i+1:]...)
		return
	}
}

// Map returns the fields as a map; nested maps become map[string]string.
func (f Fields) Map() map[string]any {
	m := make(map[string]any, len(f))
	for _, fld := range f {
		if fld.Sub != nil {
			sub := make(map[string]string, len(fld.Sub))
			for _, s := range fld.Sub {
				sub[s.Key] = s.Value
			}
			m[fld.Key] = sub
		} else {
			m[fld.Key] = fld.Value
		}
	}
	return m
}

// Parse splits text into its frontmatter fields and body. CRLF line endings
// are accepted. Text without a frontmatter block yields nil fields and the
// whole text (CRLF normalised) as body.
func Parse(text string) (Fields, string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	if !strings.HasPrefix(text, "---\n") {
		return nil, text
	}
	rest := text[len("---\n"):]
	var header, body string
	switch {
	case strings.HasPrefix(rest, "---\n"):
		header, body = "", rest[len("---\n"):]
	case rest == "---":
		header, body = "", ""
	default:
		end := strings.Index(rest, "\n---\n")
		if end >= 0 {
			header, body = rest[:end], rest[end+len("\n---\n"):]
		} else if strings.HasSuffix(rest, "\n---") {
			header, body = strings.TrimSuffix(rest, "\n---"), ""
		} else {
			return nil, text // an opening line without a closing one: not frontmatter
		}
	}
	return parseHeader(strings.Split(header, "\n")), body
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

func parseHeader(lines []string) Fields {
	fields := Fields{}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || indentOf(line) > 0 {
			continue // stray indented lines without a parent are ignored
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		// Collect the indented block that belongs to this key.
		j := i + 1
		for j < len(lines) && (strings.TrimSpace(lines[j]) == "" || indentOf(lines[j]) > 0) {
			j++
		}
		block := lines[i+1 : j]
		i = j - 1

		switch {
		case val == ">" || val == ">-" || val == "|" || val == "|-":
			fields = append(fields, Field{Key: key, Value: blockScalar(block, val[0] == '>')})
		case val == "" && hasContent(block):
			if items, isList := listItems(block); isList {
				fields = append(fields, Field{Key: key, Value: strings.Join(items, ", ")})
			} else {
				sub := Fields{}
				for _, b := range block {
					sk, sv, ok := strings.Cut(strings.TrimSpace(b), ":")
					if !ok || strings.TrimSpace(sk) == "" {
						continue
					}
					sub = append(sub, Field{Key: strings.TrimSpace(sk), Value: unquote(strings.TrimSpace(sv))})
				}
				fields = append(fields, Field{Key: key, Sub: sub})
			}
		default:
			// A plain value may continue on indented lines (YAML folding).
			parts := []string{unquote(val)}
			for _, b := range block {
				if t := strings.TrimSpace(b); t != "" {
					parts = append(parts, t)
				}
			}
			fields = append(fields, Field{Key: key, Value: strings.Join(parts, " ")})
		}
	}
	return fields
}

func hasContent(block []string) bool {
	for _, b := range block {
		if strings.TrimSpace(b) != "" {
			return true
		}
	}
	return false
}

func listItems(block []string) ([]string, bool) {
	var items []string
	for _, b := range block {
		t := strings.TrimSpace(b)
		if t == "" {
			continue
		}
		if t != "-" && !strings.HasPrefix(t, "- ") {
			return nil, false
		}
		items = append(items, unquote(strings.TrimSpace(strings.TrimPrefix(t, "-"))))
	}
	return items, true
}

func blockScalar(block []string, folded bool) string {
	minIndent := -1
	for _, b := range block {
		if strings.TrimSpace(b) == "" {
			continue
		}
		if n := indentOf(b); minIndent < 0 || n < minIndent {
			minIndent = n
		}
	}
	var lines []string
	for _, b := range block {
		if strings.TrimSpace(b) == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, strings.TrimRight(b[minIndent:], " \t"))
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if !folded {
		return strings.Join(lines, "\n")
	}
	var sb strings.Builder
	for i, l := range lines {
		switch {
		case i == 0:
		case l == "" || lines[i-1] == "":
			sb.WriteString("\n")
		default:
			sb.WriteString(" ")
		}
		sb.WriteString(l)
	}
	return sb.String()
}

func unquote(v string) string {
	if len(v) >= 2 {
		switch {
		case v[0] == '"' && v[len(v)-1] == '"':
			return unescapeDouble(v[1 : len(v)-1])
		case v[0] == '\'' && v[len(v)-1] == '\'':
			return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
		}
	}
	return v
}

func unescapeDouble(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			sb.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			sb.WriteByte('\n')
		case 't':
			sb.WriteByte('\t')
		case 'r':
			sb.WriteByte('\r')
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

// Render writes fields as a frontmatter block followed by body. Values that
// YAML would misread are double-quoted, so Parse(Render(f, b)) returns f
// and b again.
func Render(fields Fields, body string) string {
	var sb strings.Builder
	sb.WriteString("---\n")
	for _, f := range fields {
		if f.Sub != nil {
			sb.WriteString(f.Key + ":\n")
			for _, s := range f.Sub {
				sb.WriteString("  " + s.Key + ": " + quote(s.Value) + "\n")
			}
			continue
		}
		sb.WriteString(f.Key + ": " + quote(f.Value) + "\n")
	}
	sb.WriteString("---\n")
	sb.WriteString(body)
	return sb.String()
}

func quote(v string) string {
	if !needsQuote(v) {
		return v
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`)
	return `"` + r.Replace(v) + `"`
}

func needsQuote(v string) bool {
	if v == "" || v != strings.TrimSpace(v) {
		return true
	}
	if strings.ContainsAny(v, "\n\r\t") || strings.Contains(v, ": ") || strings.Contains(v, " #") || strings.HasSuffix(v, ":") {
		return true
	}
	if strings.ContainsRune(`-?:,[]{}#&*!|>'"%@`+"`", rune(v[0])) {
		return true
	}
	return false
}
