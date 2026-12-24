package frontmatter

import (
	"reflect"
	"strings"
	"testing"
)

func TestRoundTripNestedMetadata(t *testing.T) {
	var f Fields
	f.Set("name", "ntfs-perms")
	f.Set("description", "ntfs3 stores unix modes: chmod 0666 after writing")
	f.Set("metadata.type", "feedback")
	f.Set("metadata.origin_host", "fedora")
	f.Set("metadata.created", "2026-12-19")
	f.Set("metadata.updated", "2026-12-19")
	body := "Body line one.\n\n## Heading\n- item\n"

	text := Render(f, body)
	wantHead := "---\nname: ntfs-perms\ndescription: \"ntfs3 stores unix modes: chmod 0666 after writing\"\nmetadata:\n  type: feedback\n  origin_host: fedora\n  created: 2026-12-19\n  updated: 2026-12-19\n---\n"
	if !strings.HasPrefix(text, wantHead) {
		t.Errorf("Render =\n%s", text)
	}
	got, gotBody := Parse(text)
	if !reflect.DeepEqual(got, f) || gotBody != body {
		t.Errorf("round trip:\n%#v\n%q", got, gotBody)
	}
	if got.Get("metadata.type") != "feedback" || got.Get("name") != "ntfs-perms" || got.Get("missing") != "" {
		t.Errorf("Get misbehaves: %v", got.Map())
	}
	m := got.Map()
	if m["metadata"].(map[string]string)["origin_host"] != "fedora" {
		t.Errorf("Map = %v", m)
	}
	// Updating keeps positions.
	got.Set("metadata.updated", "2026-12-20")
	got.Set("description", "plain")
	if got[1].Value != "plain" || got[2].Sub[3].Value != "2026-12-20" {
		t.Errorf("Set moved fields: %#v", got)
	}
	got.Delete("metadata.created")
	got.Delete("name")
	if got.Get("name") != "" || len(got[1].Sub) != 3 {
		t.Errorf("Delete: %#v", got)
	}
}

func TestParseRealShapes(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		fields map[string]any
		body   string
	}{
		{
			name: "auto-memory with CRLF and trailing space after metadata:",
			text: "---\r\nname: desk-access\r\ndescription: User has a key — open the door directly\r\nmetadata: \r\n  node_type: memory\r\n  type: feedback\r\n---\r\nBody\r\n",
			fields: map[string]any{"name": "desk-access", "description": "User has a key — open the door directly",
				"metadata": map[string]string{"node_type": "memory", "type": "feedback"}},
			body: "Body\n",
		},
		{
			name:   "no frontmatter",
			text:   "# Title\n\ntext\n",
			fields: nil,
			body:   "# Title\n\ntext\n",
		},
		{
			name:   "unterminated",
			text:   "---\nname: x\nbody without end\n",
			fields: nil,
			body:   "---\nname: x\nbody without end\n",
		},
		{
			name:   "folded and literal block scalars, quotes, list",
			text:   "---\nname: 'it''s'\ndescription: >\n  Use when the user\n  asks.\nnotes: |\n  line 1\n  line 2\ntools:\n  - Read\n  - \"Bash\"\nempty:\nesc: \"a\\\"b\\nc\"\n---\n",
			fields: map[string]any{"name": "it's", "description": "Use when the user asks.", "notes": "line 1\nline 2", "tools": "Read, Bash", "empty": "", "esc": "a\"b\nc"},
			body:   "",
		},
		{
			name:   "empty frontmatter, closing at EOF",
			text:   "---\n---\nbody",
			fields: map[string]any{},
			body:   "body",
		},
		{
			name:   "closing line at end of file",
			text:   "---\ntitle: T\n---",
			fields: map[string]any{"title": "T"},
			body:   "",
		},
		{
			name:   "BOM and value containing colon",
			text:   "\ufeff---\nurl: http://x:80/a\n---\nb",
			fields: map[string]any{"url": "http://x:80/a"},
			body:   "b",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, body := Parse(tt.text)
			if tt.fields == nil {
				if f != nil {
					t.Errorf("fields = %#v, want none", f)
				}
			} else if !reflect.DeepEqual(f.Map(), tt.fields) {
				t.Errorf("fields = %#v\nwant %#v", f.Map(), tt.fields)
			}
			if body != tt.body {
				t.Errorf("body = %q, want %q", body, tt.body)
			}
		})
	}
}

func TestRenderQuotesWhatYAMLWouldMisread(t *testing.T) {
	values := []string{"", " padded ", "- dash", "#hash", "a: b", "x #y", "ends:", "line\nbreak", `back\slash "q"`, "'single'", "plain words", "100% sure", "@at"}
	for _, v := range values {
		var f Fields
		f.Set("k", v)
		got, _ := Parse(Render(f, ""))
		if got.Get("k") != v {
			t.Errorf("value %q came back as %q via\n%s", v, got.Get("k"), Render(f, ""))
		}
	}
}
