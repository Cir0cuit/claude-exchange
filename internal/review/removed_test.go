package review

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Cir0cuit/claude-exchange/internal/items"
)

// What another host removed is a group of its own, with its own answers.
func TestReviewRemovedItems(t *testing.T) {
	w := emptyWorld(t)
	withDisplay(t, true)
	settings := obj{"effortLevel": "medium", "first": 1, "second": 2}
	w.local("settings.json", mustJSON(t, settings))
	w.mirror("settings.json", mustJSON(t, settings))
	if _, err := items.Pending(w.env()); err != nil {
		t.Fatal(err)
	}
	w.mirror("settings.json", mustJSON(t, obj{"effortLevel": "medium", "zoom": true}))

	b := newBrowser(t, map[string]string{"setting:first": "merge", "setting:second": "decline", "setting:zoom": "merge"})
	var out bytes.Buffer
	if code := Run(w.env(), Options{Timeout: testWait, Open: b.open}, &out); code != ExitOK {
		t.Fatalf("exit code %d\n%s", code, out.String())
	}
	<-b.done
	group := strings.Index(b.page, "<h2>Settings removed on another host <span>(2)</span></h2>")
	if group < 0 || group < strings.Index(b.page, `data-id="setting:zoom"`) {
		t.Fatalf("the removed settings are no group after the others:\n%s", b.page)
	}
	for part, want := range map[string]bool{"<span>Remove here</span>": true, "<span>Keep</span>": true, "<span>Merge</span>": false, "from fedora</span>": false, "<pre>1</pre>": true} {
		if strings.Contains(b.page[group:], part) != want {
			t.Errorf("%q in the group: want %v", part, want)
		}
	}
	for _, want := range []string{
		"(3 items): 1 to bring here, 1 to remove here, 1 declined, 0 left for later.\n",
		"- setting:zoom\n",
		"- setting:first (remove it from this host)\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
	if got := w.decisions(); len(got) != 1 || got["removed:setting:second@fedora"] != "declined (on the review page)" {
		t.Errorf("decisions = %v", got)
	}
}
