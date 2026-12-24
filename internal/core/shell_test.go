package core

import "testing"

func TestShellWord(t *testing.T) {
	for in, want := range map[string]string{
		"nas:/share/claude-exchange": "nas:/share/claude-exchange",
		"":                           "''",
		"/home/o'brien/cx":           `'/home/o'\''brien/cx'`,
		"a;b":                        "'a;b'",
		"$(x)":                       "'$(x)'",
		"two words":                  "'two words'",
		"~/x":                        "'~/x'",
	} {
		if got := ShellWord(in); got != want {
			t.Errorf("ShellWord(%q) = %s, want %s", in, got, want)
		}
	}
}
