package core

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

var reservedNames = func() map[string]bool {
	m := map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}
	for i := 1; i <= 9; i++ {
		m["COM"+strconv.Itoa(i)] = true
		m["LPT"+strconv.Itoa(i)] = true
	}
	return m
}()

func escapeByte(sb *strings.Builder, c byte) {
	fmt.Fprintf(sb, "%%%02X", c)
}

// ShareSafeName escapes one path component so NTFS and Windows accept it
// (DESIGN §2): < > : " | ? * \ and control characters become %XX, a literal %
// becomes %25, a trailing dot or space becomes %XX, and reserved device
// names (CON, PRN, AUX, NUL, COM1-9, LPT1-9, with or without extension) get
// a % prefix. Names that need none of this are returned unchanged.
func ShareSafeName(name string) string {
	if name == "" {
		return name
	}
	var sb strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 0x20 || c == 0x7f || strings.IndexByte(`<>:"|?*\%`, c) >= 0 {
			escapeByte(&sb, c)
		} else {
			sb.WriteByte(c)
		}
	}
	out := sb.String()
	if last := out[len(out)-1]; last == '.' || last == ' ' {
		var t strings.Builder
		t.WriteString(out[:len(out)-1])
		escapeByte(&t, last)
		out = t.String()
	}
	base, _, _ := strings.Cut(name, ".")
	if reservedNames[strings.ToUpper(strings.TrimRight(base, " "))] {
		out = "%" + out
	}
	return out
}

// UnshareName reverses ShareSafeName.
func UnshareName(name string) string {
	if !strings.Contains(name, "%") {
		return name
	}
	var sb strings.Builder
	for i := 0; i < len(name); i++ {
		if name[i] == '%' && i+2 < len(name) {
			if v, err := strconv.ParseUint(name[i+1:i+3], 16, 8); err == nil {
				sb.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		if name[i] == '%' {
			continue // the device-name prefix
		}
		sb.WriteByte(name[i])
	}
	return sb.String()
}

// ShareSafeRel escapes every component of a relative path with
// ShareSafeName. Both '/' and the OS separator split components; empty and
// "." components are dropped. The result uses the OS separator.
func ShareSafeRel(rel string) string {
	parts := strings.FieldsFunc(rel, func(r rune) bool {
		return r == '/' || r == filepath.Separator
	})
	out := parts[:0]
	for _, p := range parts {
		if p == "." {
			continue
		}
		out = append(out, ShareSafeName(p))
	}
	return strings.Join(out, string(filepath.Separator))
}

// ValidateName checks a name that comes from a tool argument and becomes a
// file or folder name (DESIGN §6): not empty, at most 80 characters, no path
// separators, no "..", and none of the characters Windows rejects.
func ValidateName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return errors.New("the name is empty")
	case utf8.RuneCountInString(name) > 80:
		return fmt.Errorf("the name %q is longer than 80 characters", name)
	case strings.ContainsAny(name, `/\`):
		return fmt.Errorf("the name %q must not contain / or \\", name)
	case strings.Contains(name, ".."):
		return fmt.Errorf("the name %q must not contain ..", name)
	case name == ".":
		return errors.New(`the name "." is not allowed`)
	case strings.ContainsAny(name, `<>:"|?*`):
		return fmt.Errorf(`the name %q must not contain any of < > : " | ? *`, name)
	case ShareSafeName(strings.ReplaceAll(name, "%", "_")) != strings.ReplaceAll(name, "%", "_"):
		return fmt.Errorf("the name %q is not usable on Windows (control character, trailing dot or space, or a device name)", name)
	}
	return nil
}

// Slug turns a project path into Claude Code's project folder name: every
// character outside [A-Za-z0-9] becomes '-'. Characters outside the Basic
// Multilingual Plane become two dashes, as JavaScript counts them as two.
func Slug(path string) string {
	var sb strings.Builder
	for _, r := range path {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			sb.WriteRune(r)
		case r > 0xFFFF:
			sb.WriteString("--")
		default:
			sb.WriteByte('-')
		}
	}
	return sb.String()
}

// KebabSlug turns a title into a short lower-case file name part:
// "Fix the NTFS mount!" → "fix-the-ntfs-mount". At most 50 characters;
// "untitled" when nothing usable remains.
func KebabSlug(title string) string {
	const maxLen = 50
	var sb strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && sb.Len() > 0 {
				sb.WriteByte('-')
			}
			dash = false
			sb.WriteRune(r)
		} else {
			dash = true
		}
	}
	s := sb.String()
	if len(s) > maxLen {
		// Cut at a word boundary when one is near enough.
		cut := s[:maxLen]
		if s[maxLen] != '-' {
			if i := strings.LastIndexByte(cut, '-'); i >= maxLen/2 {
				cut = cut[:i]
			}
		}
		s = strings.TrimRight(cut, "-")
	}
	if s == "" {
		return "untitled"
	}
	return s
}

// ExpandHome replaces a leading "~/" (or "~\") with home.
func ExpandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return filepath.Join(home, path[2:])
	}
	return path
}
