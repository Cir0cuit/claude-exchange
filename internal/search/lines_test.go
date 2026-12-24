package search

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestLineReader(t *testing.T) {
	long := strings.Repeat("x", 3<<20) // larger than the reader's buffer
	input := "one\r\n" + long + "\n\nlast-without-newline"
	lr := newLineReader()
	lr.reset(strings.NewReader(input))
	want := []string{"one", long, "", "last-without-newline"}
	var off int64
	for i, w := range want {
		line, o, raw, err := lr.next()
		if err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if string(line) != w || o != off || lr.num != i+1 {
			t.Fatalf("line %d: got %d bytes at %d, want %d bytes at %d", i+1, len(line), o, len(w), off)
		}
		if got := input[o : o+int64(raw)]; strings.TrimRight(got, "\r\n") != w {
			t.Fatalf("line %d: raw range wrong", i+1)
		}
		off += int64(raw)
	}
	if _, _, _, err := lr.next(); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestPrefilter(t *testing.T) {
	tests := []struct {
		literal, line string
		want          bool
	}{
		{"needle", `{"text":"a NeEdLe here"}`, true},
		{"needle", `{"text":"needl"}`, false},
		{"needle", "needle", true},
		{"needle", "", false},
		{"zz9", "xxZZ9", true},
		{"zz9", "zz8 zz 9", false},
		{`C:\Users\bob`, `{"cwd":"C:\\Users\\bob"}`, true}, // escaped in JSON: needle is "Users"
		{`say "hi"`, `"say \"hi\""`, true},
		{"größe", `"GRÖSSE"`, true}, // needle is only "gr": a superset is fine
		{"größe", `"klein"`, false},
		{"größe", `"Größe"`, true},
		{"", "anything", true},
		{"ü", "anything", true}, // no ASCII part: everything passes
		{"aaa", "aaaa", true},
		{"ab", "aAaB", true},
	}
	for _, tc := range tests {
		if got := newPrefilter(tc.literal).match([]byte(tc.line)); got != tc.want {
			t.Errorf("prefilter(%q).match(%q) = %v, want %v", tc.literal, tc.line, got, tc.want)
		}
	}
}

// The pre-filter must agree with a plain case-insensitive search for ASCII.
func TestPrefilterMatchesNaive(t *testing.T) {
	hay := []byte("The quick brown Fox jumps over the lazy dog; THE END. x-y_z/0.9 {fox}")
	for i := 0; i < len(hay); i++ {
		for j := i + 1; j <= len(hay) && j <= i+6; j++ {
			lit := string(hay[i:j])
			if longestSafeRun(lit) != lit {
				continue
			}
			for _, h := range [][]byte{hay, bytes.ToUpper(hay), hay[:len(hay)/2]} {
				want := bytes.Contains(bytes.ToLower(h), bytes.ToLower([]byte(lit)))
				if got := newPrefilter(lit).match(h); got != want {
					t.Fatalf("match(%q, %q) = %v, want %v", lit, h, got, want)
				}
			}
		}
	}
}

func TestRequiredLiteral(t *testing.T) {
	tests := map[string]string{
		`hello`:             "hello",
		`(?i)Hello\s+world`: "hello",
		`foo|bar`:           "",
		`a.*longer`:         "longer",
		`(needle)+x`:        "needle",
		`z?abc`:             "abc",
		`[`:                 "",
		`^\d+ apples$`:      " apples",
	}
	for expr, want := range tests {
		got := requiredLiteral(expr)
		if strings.ToLower(got) != strings.ToLower(want) {
			t.Errorf("requiredLiteral(%q) = %q, want %q", expr, got, want)
		}
	}
}

func BenchmarkPrefilterMatch(b *testing.B) {
	line := bytes.Repeat([]byte(`{"type":"text","text":"some ordinary transcript content, nothing special"},`), 20000)
	p := newPrefilter("ntfs3 mount")
	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	for b.Loop() {
		if p.match(line) {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkLineReader(b *testing.B) {
	data := bytes.Repeat([]byte(strings.Repeat("y", 900)+"\n"), 20000)
	lr := newLineReader()
	r := bytes.NewReader(data)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		r.Reset(data)
		lr.reset(r)
		for {
			if _, _, _, err := lr.next(); err != nil {
				break
			}
		}
	}
}
