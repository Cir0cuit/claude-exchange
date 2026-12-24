package items

import (
	"sort"
	"strings"

	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// additions compares two values of one setting element by element and
// returns what the other host has that this one lacks. Nothing that is here
// is ever offered for removal or reordering.
//
// Two arrays are compared as sets: an element is the same when its canonHash
// is the same, so the order of entries and the key order inside a record do
// not matter, and a record is always one whole element. Two objects are
// compared by member: a member whose key is missing here is an addition (its
// element hash is canonHash of [key, value]); a member that is here with
// another value is not. Callers pass objects only for settings that may be
// split this way (see settingAdditions).
//
// declined holds the element hashes of an earlier declined decision; those
// elements are not offered again. adds is a []any or an *ojson.Object with
// only the additions, in the other host's order; hashes are their element
// hashes in the same order; onlyHere counts the elements that only this
// host has. ok is false when the two values are not both arrays or both
// objects.
func additions(theirs, mine any, declined []string) (adds any, hashes []string, onlyHere int, ok bool) {
	skip := map[string]bool{}
	for _, h := range declined {
		skip[h] = true
	}
	switch t := theirs.(type) {
	case []any:
		m, isArr := mine.([]any)
		if !isArr {
			return nil, nil, 0, false
		}
		have := map[string]bool{}
		for _, x := range m {
			have[canonHash(x)] = true
		}
		list := []any{}
		theirSet := map[string]bool{}
		for _, x := range t {
			h := canonHash(x)
			if theirSet[h] {
				continue // listed twice there
			}
			theirSet[h] = true
			if have[h] || skip[h] {
				continue
			}
			list = append(list, x)
			hashes = append(hashes, h)
		}
		for h := range have {
			if !theirSet[h] {
				onlyHere++
			}
		}
		return list, hashes, onlyHere, true
	case *ojson.Object:
		m, isObj := mine.(*ojson.Object)
		if !isObj || t == nil || m == nil {
			return nil, nil, 0, false
		}
		out := ojson.NewObject()
		for _, k := range t.Keys() {
			if m.Has(k) {
				continue
			}
			v, _ := t.Get(k)
			h := canonHash([]any{k, v})
			if skip[h] {
				continue
			}
			out.Set(k, v)
			hashes = append(hashes, h)
		}
		for _, k := range m.Keys() {
			if !t.Has(k) {
				onlyHere++
			}
		}
		return out, hashes, onlyHere, true
	}
	return nil, nil, 0, false
}

// memberwiseSettings are the object settings whose members are compared one
// by one. Every other object setting is one value and is never split.
var memberwiseSettings = map[string]bool{"modelSettings": true}

// settingAdditions is additions for the setting named key: arrays are always
// compared element by element, objects only for the settings in
// memberwiseSettings. ok is false for everything else (scalars, records such
// as "attribution", values of different types).
func settingAdditions(key string, theirs, mine any, declined []string) (adds any, hashes []string, onlyHere int, ok bool) {
	if _, isObj := theirs.(*ojson.Object); isObj {
		top, _, _ := strings.Cut(key, ".")
		if key != top || !memberwiseSettings[top] {
			return nil, nil, 0, false
		}
	}
	return additions(theirs, mine, declined)
}

// countElements is the number of elements additions compares in v: entries
// of an array, members of an object, 0 for anything else.
func countElements(v any) int {
	switch t := v.(type) {
	case []any:
		return len(t)
	case *ojson.Object:
		return t.Len()
	}
	return 0
}

// mergeElems joins the element hashes of an earlier declined decision with
// the ones declined now, sorted and without repeats, so that an entry
// declined once stays declined when another entry is declined later.
func mergeElems(earlier, now []string) []string {
	set := map[string]bool{}
	for _, h := range earlier {
		set[h] = true
	}
	for _, h := range now {
		set[h] = true
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for h := range set {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}
