package items

import (
	"reflect"
	"testing"
)

func TestSplitClaudeMD(t *testing.T) {
	type want struct{ key, title, body string }
	tests := []struct {
		name string
		in   string
		want []want
	}{
		{
			name: "wrapper heading is not an item",
			in:   "# Instructions\n\n## One\n\nrule one\n\n## Two\nrule two\n",
			want: []want{{"one", "One", "rule one"}, {"two", "Two", "rule two"}},
		},
		{
			name: "empty heading followed by same level stays",
			in:   "# Empty\n\n# Next\nbody\n",
			want: []want{{"empty", "Empty", ""}, {"next", "Next", "body"}},
		},
		{
			name: "fence containing hash lines",
			in:   "## Commits\n\nexample:\n```\n# not a heading\n## nor this\n```\nafter\n",
			want: []want{{"commits", "Commits", "example:\n```\n# not a heading\n## nor this\n```\nafter"}},
		},
		{
			name: "CRLF line ends",
			in:   "# A\r\n\r\nline one\r\nline two\r\n\r\n# B\r\nb\r\n",
			want: []want{{"a", "A", "line one\nline two"}, {"b", "B", "b"}},
		},
		{
			name: "MANDATORY suffix and closing hashes",
			in:   "# Release Notes (MANDATORY)\nx\n## Other ##\ny\n",
			want: []want{{"release-notes", "Release Notes", "x"}, {"other", "Other", "y"}},
		},
		{
			name: "missing blank line before a heading",
			in:   "# A\ntext\n# B\nmore\n",
			want: []want{{"a", "A", "text"}, {"b", "B", "more"}},
		},
		{
			name: "level three stays in the body",
			in:   "## A\nintro\n### Sub\ndetail\n",
			want: []want{{"a", "A", "intro\n### Sub\ndetail"}},
		},
		{
			name: "preamble and duplicate headings",
			in:   "free text\n\n# Dup\none\n# Dup\ntwo\n",
			want: []want{{"preamble", "(text before the first heading)", "free text"}, {"dup", "Dup", "one"}, {"dup-2", "Dup", "two"}},
		},
		{
			name: "no space after hashes is not a heading",
			in:   "# A\n#hashtag\n",
			want: []want{{"a", "A", "#hashtag"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []want
			for _, s := range splitClaudeMD(tt.in) {
				got = append(got, want{s.key, s.title, s.body})
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestSplitClaudeMDText(t *testing.T) {
	secs := splitClaudeMD("# A (MANDATORY)\r\n\r\nbody\r\n\r\n\r\n")
	if len(secs) != 1 || secs[0].text != "# A (MANDATORY)\n\nbody" {
		t.Fatalf("sections = %+v", secs)
	}
}
