package bank

import (
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/core/frontmatter"
)

func TestHandoffCreateListClose(t *testing.T) {
	newShare(t)
	env := envAs(t, "fedora", "2026-12-19T10:00:00Z")
	create := func(title, to string) Handoff {
		t.Helper()
		h, err := HandoffCreate(env, Handoff{Title: title, To: to, Body: "## Goal\nDo it.\r\n"})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	a := create("Fix the printer: tray two", "windows")
	env = envAs(t, "debian", "2026-12-19T11:00:00Z")
	b := create("All hosts: update claude-exchange", "")
	c := create("Debian only", "debian")
	d := create("Debian only", "DEBIAN") // same second and title: unique id

	if !strings.HasSuffix(a.ID, "-fix-the-printer-tray-two") || a.ID[:8] != "20261219" {
		t.Errorf("id = %q", a.ID)
	}
	if d.ID != c.ID+"-2" || d.To != "debian" {
		t.Errorf("duplicate id %q (first %q), to %q", d.ID, c.ID, d.To)
	}
	f, body := frontmatter.Parse(readFile(t, a.Path))
	wantKeys := []string{"title", "from", "to", "created", "status", "closed", "closed_by"}
	for i, k := range wantKeys {
		if i >= len(f) || f[i].Key != k {
			t.Fatalf("frontmatter keys = %v, want %v", f, wantKeys)
		}
	}
	if f.Get("title") != "Fix the printer: tray two" || f.Get("from") != "fedora" || f.Get("to") != "windows" ||
		f.Get("status") != "open" || body != "## Goal\nDo it.\n" {
		t.Errorf("handoff file: %v body %q", f.Map(), body)
	}
	if b.To != "all" {
		t.Errorf("empty to = %q, want all", b.To)
	}

	if _, err := HandoffClose(env, c.ID+".md", "Done, see commit abc."); err != nil {
		t.Fatal(err)
	}
	closed, err := HandoffGet(env, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if closed.Status != "done" || closed.ClosedBy != "debian" || closed.Closed == "" ||
		!strings.HasSuffix(closed.Body, "Do it.\n\n## Outcome\n\nDone, see commit abc.\n") {
		t.Errorf("closed = %+v", closed)
	}
	_, err = HandoffClose(env, c.ID, "again")
	wantErr(t, err, "already closed")
	_, err = HandoffClose(env, "20990101-000000-nope", "")
	wantErr(t, err, "no handoff")

	ids := func(hs []Handoff) string {
		var out []string
		for _, h := range hs {
			out = append(out, h.ID)
		}
		return strings.Join(out, ",")
	}
	cases := []struct {
		status, host string
		want         []Handoff
	}{
		{"", "", []Handoff{d, c, b, a}},
		{"all", "all", []Handoff{d, c, b, a}},
		{"open", "", []Handoff{d, b, a}},
		{"done", "", []Handoff{c}},
		{"open", "debian", []Handoff{d, b}},
		{"", "windows", []Handoff{b, a}},
		{"open", "fedora", []Handoff{b}},
	}
	for _, tc := range cases {
		got, err := HandoffList(env, tc.status, tc.host)
		if err != nil {
			t.Fatal(err)
		}
		if ids(got) != ids(tc.want) {
			t.Errorf("HandoffList(%q, %q) = %s, want %s", tc.status, tc.host, ids(got), ids(tc.want))
		}
	}
	_, err = HandoffList(env, "closed", "")
	wantErr(t, err, "not open, done or all")
	assertSharePerms(t, env.ShareRoot)
}

func TestHandoffCreateRefusesBadInput(t *testing.T) {
	env := newEnv(t)
	_, err := HandoffCreate(env, Handoff{Title: " \n"})
	wantErr(t, err, "needs a title")
	_, err = HandoffCreate(env, Handoff{Title: "x", To: "../windows"})
	wantErr(t, err, "not a host name")
	if hs, err := HandoffList(env, "", ""); err != nil || len(hs) != 0 {
		t.Errorf("HandoffList on an empty share = %v, %v", hs, err)
	}
}
