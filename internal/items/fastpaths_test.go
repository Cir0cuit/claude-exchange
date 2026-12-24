package items

import (
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// homeRefsWholeText is homeRefs as the expressions define it: each one run
// over the whole text.
func homeRefsWholeText(text string) []string {
	type hit struct {
		pos int
		ref string
	}
	var hits []hit
	for _, re := range homeRefREs {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			user, folder := text[m[2]:m[3]], text[m[4]:m[5]]
			if strings.HasPrefix(folder, ".") || commonHomeFolders[strings.ToLower(folder)] {
				continue
			}
			hits = append(hits, hit{pos: m[0], ref: user + "/" + folder})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	var out []string
	seen := map[string]bool{}
	for _, h := range hits {
		if seen[h.ref] {
			continue
		}
		seen[h.ref] = true
		out = append(out, h.ref)
		if len(out) == maxHomeRefs {
			break
		}
	}
	return out
}

// pathTexts are texts around every edge of the path expressions, and texts
// put together at random from the pieces those expressions care about.
func pathTexts() []string {
	texts := []string{
		"", "/", ":", "C:", "C:\\", "C:/", "c:/x", "xC:\\", "1C:\\", " C:\\", "\nC:\\", "éC:\\", "https://example.com/opt/x", "see /opt/x",
		"/home/", "/home/u/lab/", "x/home/u/lab/", " /home/u/lab/", "\n/home/u/lab/", "a\n/home/u/lab/x\n/root/bin/y\n", "~/home/u/lab/",
		"host:/home/u/lab/", "é/home/u/lab/", "(/Users/me/proj/)", "/root/tools/x", "x /root/tools/x", "/rooted/x/", "/usr", "/usr/", "a/usr/", "=/usr/bin",
		"C:\\Users\\wu\\proj\\x", "abC:\\Users\\wu\\proj\\x", "C:/Users/wu/proj/x and D:\\users\\wu\\lab\\", "C:\\\\Users\\\\wu\\\\proj\\\\x",
		"C:\\Users\\wu\\.hidden\\x and C:\\Users\\wu\\Downloads\\x", "/home/u/.config/x /home/u/Documents/y /home/u/work/z",
		"line one\r\n/home/u/lab/x\r\n", "tab\t/home/u/lab/x", "/home/u/lab", "/home/u/lab/\n", "/home//lab/", "/home/u//",
		"/media/x", "file:///home/u/lab/x", "a:/b", "ab:/c", "a1:/c", "_c:/x", "-c:\\x", ".c:/x", "\xffC:\\x", "\xff/home/u/lab/",
		strings.Repeat("/home/u/lab/x\n", 3) + "C:\\Users\\wu\\proj\\x\n/root/r/x\n",
	}
	var many []string
	for i := 0; i < 30; i++ {
		many = append(many, "/home/u"+strings.Repeat("x", i)+"/f"+strings.Repeat("y", i)+"/z")
	}
	texts = append(texts, strings.Join(many, "\n"), strings.Join(many, " "))
	pieces := []string{
		"/home/", "/Users/", "/root/", "/usr/", "/opt/", "/tmp/", "/media/", "C:", "c:", "\\", "/", "Users", "users", "sers", ":", "\n", " ", "\t", "\r\n",
		"u", "wu", "lab", "proj", ".x", "Documents", "a", "Z", "9", ".", "_", "~", "-", "\"", "'", "`", "<", "é", "\xff", "https://", "x.y/",
	}
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < 4000; i++ {
		var sb strings.Builder
		for n := rnd.Intn(14); n >= 0; n-- {
			sb.WriteString(pieces[rnd.Intn(len(pieces))])
		}
		texts = append(texts, sb.String())
	}
	return texts
}

// The searches for absolute paths and home folders look only at the places
// where the expressions could match. They give the answer of the
// expressions on every text.
func TestPathSearchesAnswerLikeTheExpressions(t *testing.T) {
	abs, refs := 0, 0
	for _, text := range pathTexts() {
		if got, want := hasUnixAbs(text), unixAbsRE.MatchString(text); got != want {
			t.Errorf("hasUnixAbs(%q) = %v, the expression says %v", text, got, want)
		}
		if got, want := hasDrivePath(text), driveRE.MatchString(text); got != want {
			t.Errorf("hasDrivePath(%q) = %v, the expression says %v", text, got, want)
		}
		got, want := homeRefs(text), homeRefsWholeText(text)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("homeRefs(%q) = %v, the expressions say %v", text, got, want)
		}
		if hasAbsPath(text) {
			abs++
		}
		if len(want) > 0 {
			refs++
		}
	}
	// The texts must exercise both answers.
	if abs < 100 || refs < 20 {
		t.Errorf("only %d texts with an absolute path and %d with a home folder", abs, refs)
	}
}

// The skills of a host are read side by side. The entries still come in the
// order of the folder, each with its own files, and a second run with the
// warm cache gives the same.
func TestSkillEntriesKeepTheOrderOfTheFolder(t *testing.T) {
	f := newFixture(t)
	var want []string
	for i := 0; i < 40; i++ {
		name := "skill-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		want = append(want, name)
		f.mirror("windows", "skills/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: Skill "+name+"\n---\nWorks in /home/u/"+name+"/data.\n")
		f.mirror("windows", "skills/"+name+"/notes.txt", strings.Repeat(name+"\n", i+1))
	}
	// Not a skill folder: a file, and a folder that is left out.
	f.mirror("windows", "skills/README.txt", "not a skill\n")
	f.mirror("windows", "skills/.trash/old/SKILL.md", "---\nname: old\n---\n")
	s := f.mirrorSide("windows")
	s.cache = loadHashCache(f.env)
	first, err := skillEntries(s)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range first {
		got = append(got, e.key)
		if len(e.files) != 2 || !reflect.DeepEqual(e.refs, []string{"u/" + e.key}) || e.title != "Skill "+e.key {
			t.Errorf("%s: files %v refs %v title %q", e.key, e.files, e.refs, e.title)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v", got)
	}
	s.cache.save(true)
	s.cache = loadHashCache(f.env)
	again, err := skillEntries(s)
	if err != nil || len(again) != len(first) {
		t.Fatalf("second run: %d entries, %v", len(again), err)
	}
	for i := range first {
		if again[i].key != first[i].key || again[i].hash != first[i].hash {
			t.Errorf("second run differs at %d: %s %s, first %s %s", i, again[i].key, again[i].hash, first[i].key, first[i].hash)
		}
	}
}
