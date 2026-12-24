package app

import "github.com/Cir0cuit/claude-exchange/internal/items"

// The review page (internal/review) shows the same items as the list of
// diff. It uses the wording below, so that a note reads the same in
// the terminal and on the page.

// KindTitle heads the items of one kind: "CLAUDE.md rules", "Settings".
func KindTitle(kind string) string {
	return kindTitle(kind)
}

// ComesWith words what comes with an item and is decided with it: "3 hooks
// and a status line (this host has its own status line)". "" when it comes
// alone.
func ComesWith(it items.Item) string {
	return partsPhrase(it, true)
}

// ListNotes are the notes of an item's list line, without its sources: what
// comes with it, what claude-exchange noticed about it, other versions and an earlier
// decision.
func ListNotes(it items.Item) []string {
	var notes []string
	if p := partsPhrase(it, true); p != "" {
		notes = append(notes, "comes with "+p)
	}
	notes = append(notes, flagNotes(it)...)
	for _, n := range []string{versionsNote(it), decisionNote(it)} {
		if n != "" {
			notes = append(notes, n)
		}
	}
	return notes
}

// Parts lists what comes with an item, each part once.
func Parts(it items.Item) []items.Part {
	return distinctParts(it)
}
