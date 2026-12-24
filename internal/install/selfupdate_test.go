package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

func setVersion(t *testing.T, v string) {
	old := core.Version
	core.Version = v
	t.Cleanup(func() { core.Version = old })
}

// installed puts an old local binary and an old skill in place.
func installed(t *testing.T, te *testEnv, env *core.Env) {
	writeFile(t, env.LocalBin, "binary v1")
	writeFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md"), skillText("v1"))
	writeFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "gone.md"), "removed upstream\n")
}

func TestSelfUpdate(t *testing.T) {
	var (
		oldSkill = skillText("v1")
		newSkill = skillText("v2")
	)
	localExe := func(env *core.Env) string { return env.LocalBin }
	tests := []struct {
		name      string
		version   string // the version of the running program; the share holds v2
		noLocal   bool
		exe       func(*core.Env) string
		noShareBn bool
		want      Updated
	}{
		{name: "version differs", version: "v1", exe: localExe, want: Updated{Binary: true, Skill: true}},
		// The binary is current, the skill is not: the skill is refreshed
		// and the binary is left alone.
		{name: "same version, skill differs", version: "v2", exe: localExe, want: Updated{Skill: true}},
		{name: "running from the share", version: "v1",
			exe: func(env *core.Env) string { return env.SharePath("bin", "claude-exchange-linux-amd64") }},
		{name: "same version, running from the share", version: "v2",
			exe: func(env *core.Env) string { return env.SharePath("bin", "claude-exchange-linux-amd64") }},
		{name: "not installed", version: "v1", noLocal: true, exe: localExe},
		{name: "same version, not installed", version: "v2", noLocal: true, exe: localExe},
		// The share announces a version it has no binary of for this OS:
		// its skill is not for the program installed here.
		{name: "no binary for this OS", version: "v1", noShareBn: true, exe: localExe},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			te := newTestEnv(t)
			env := te.load(t)
			setVersion(t, tc.version)
			if !tc.noLocal {
				installed(t, te, env)
			}
			if tc.noShareBn {
				must(t, os.Remove(env.SharePath("bin", "claude-exchange-linux-amd64")))
			}
			got, err := selfUpdate(env, tc.exe(env), "linux", "amd64")
			must(t, err)
			if got != tc.want {
				t.Fatalf("updated = %+v, want %+v", got, tc.want)
			}
			skillFile := filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md")
			if tc.noLocal {
				if fileExists(env.LocalBin) || fileExists(skillFile) {
					t.Fatal("created a local binary or skill where claude-exchange was not installed")
				}
				return
			}
			wantBinary := "binary v1"
			if tc.want.Binary {
				wantBinary = "binary v2"
			}
			if got := readFile(t, env.LocalBin); got != wantBinary {
				t.Errorf("local binary is %q, want %q", got, wantBinary)
			}
			skill := readFile(t, skillFile)
			gone := filepath.Join(te.claudeDir, "skills", "claude-exchange", "gone.md")
			if tc.want.Skill {
				if skill != newSkill || fileExists(gone) || readFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "ref", "notes.md")) != "notes\n" {
					t.Error("skill not refreshed")
				}
			} else if skill != oldSkill || !fileExists(gone) {
				t.Error("skill changed where it should not have")
			}
			if tc.want == (Updated{}) {
				return
			}
			// Everything is in step now: the next check changes nothing,
			// even though the running version is still the old one.
			again, err := selfUpdate(env, env.LocalBin, "linux", "amd64")
			must(t, err)
			if again != (Updated{}) {
				t.Errorf("second run changed something: %+v", again)
			}
		})
	}
}

// A skill that was changed or damaged on this host, or changed on the share
// without a new version, is put right at the next check, whatever the
// version of the running program.
func TestSelfUpdateRefreshesSkillWheneverItDiffers(t *testing.T) {
	shareSkill := skillText("v2")
	for _, version := range []string{"v2", "v1"} {
		t.Run("running "+version, func(t *testing.T) {
			te := newTestEnv(t)
			env := te.load(t)
			setVersion(t, version)
			installed(t, te, env)
			skillDir := filepath.Join(te.claudeDir, "skills", "claude-exchange")
			first, err := selfUpdate(env, env.LocalBin, "linux", "amd64")
			must(t, err)
			if !first.Skill {
				t.Fatal("skill not refreshed at the first check")
			}
			binary := readFile(t, env.LocalBin)

			steps := []struct {
				name   string
				change func()
			}{
				{"edited here", func() { writeFile(t, filepath.Join(skillDir, "SKILL.md"), shareSkill+"edited by hand\n") }},
				{"same size, other text", func() {
					writeFile(t, filepath.Join(skillDir, "SKILL.md"), strings.Replace(shareSkill, "v2", "v9", 1))
				}},
				{"file removed here", func() { must(t, os.Remove(filepath.Join(skillDir, "ref", "notes.md"))) }},
				{"extra file here", func() { writeFile(t, filepath.Join(skillDir, "extra.md"), "x\n") }},
				{"skill folder removed here", func() { must(t, os.RemoveAll(skillDir)) }},
				{"changed on the share, same version", func() {
					writeFile(t, filepath.Join(te.share, "skill", "claude-exchange", "SKILL.md"), shareSkill+"one more line\n")
				}},
			}
			for _, step := range steps {
				step.change()
				got, err := selfUpdate(env, env.LocalBin, "linux", "amd64")
				must(t, err)
				if got != (Updated{Skill: true}) {
					t.Fatalf("%s: updated = %+v, want only the skill", step.name, got)
				}
				want := readFile(t, filepath.Join(te.share, "skill", "claude-exchange", "SKILL.md"))
				if readFile(t, filepath.Join(skillDir, "SKILL.md")) != want ||
					readFile(t, filepath.Join(skillDir, "ref", "notes.md")) != "notes\n" ||
					fileExists(filepath.Join(skillDir, "extra.md")) {
					t.Fatalf("%s: the skill is not a copy of the share's", step.name)
				}
				if readFile(t, env.LocalBin) != binary {
					t.Fatalf("%s: the binary was touched", step.name)
				}
				if again, _ := selfUpdate(env, env.LocalBin, "linux", "amd64"); again != (Updated{}) {
					t.Fatalf("%s: second run changed something: %+v", step.name, again)
				}
			}
		})
	}
}

// A skill that is up to date is only read: no file of it is written again.
func TestSelfUpdateLeavesCurrentSkillUntouched(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	setVersion(t, "v2")
	installed(t, te, env)
	if got, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || !got.Skill {
		t.Fatalf("got %+v, %v", got, err)
	}
	skillFile := filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md")
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	must(t, os.Chtimes(skillFile, old, old))
	if got, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || got != (Updated{}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	st, err := os.Stat(skillFile)
	must(t, err)
	if !st.ModTime().Equal(old) {
		t.Error("an unchanged skill file was written again")
	}
}

// Without a skill on the share nothing is removed here.
func TestSelfUpdateKeepsSkillWhenShareHasNone(t *testing.T) {
	te := newTestEnv(t)
	env := te.load(t)
	setVersion(t, "v2")
	installed(t, te, env)
	must(t, os.RemoveAll(filepath.Join(te.share, "skill")))
	if got, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || got != (Updated{}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if readFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md")) != skillText("v1") {
		t.Error("the installed skill was changed")
	}
}

func TestSelfUpdateSwitchedOff(t *testing.T) {
	te := newTestEnv(t)
	writeFile(t, filepath.Join(te.configDir, "config.json"), `{"self_update": false}`)
	env := te.load(t)
	setVersion(t, "v1")
	installed(t, te, env)
	if up, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || up != (Updated{}) {
		t.Errorf("updated = %+v, %v", up, err)
	}
	must(t, env.SaveConfig())
	if te.load(t).Config.UpdatesItself() {
		t.Error("saving the config switched it on again")
	}
}

func TestSelfUpdateUnavailableShare(t *testing.T) {
	te := newTestEnv(t)
	t.Setenv("CLAUDE_EXCHANGE_SHARE", filepath.Join(t.TempDir(), "nothing"))
	env := te.load(t)
	setVersion(t, "v1")
	installed(t, te, env)
	if got, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); got != (Updated{}) || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestReplaceBinaryWindowsRename(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "new.exe")
	dst := filepath.Join(dir, "claude-exchange.exe")
	writeFile(t, src, "new")
	writeFile(t, dst, "old")
	writeFile(t, dst+".old", "stale")
	changed, err := replaceBinary(src, dst, "windows")
	must(t, err)
	if !changed || readFile(t, dst) != "new" {
		t.Fatal("not replaced")
	}
	// On Linux nothing holds the old file open, so the .old copies are gone.
	if fileExists(dst + ".old") {
		t.Error("stale .old left behind")
	}
	if changed, _ := replaceBinary(src, dst, "windows"); changed {
		t.Error("replaced an identical copy")
	}
}

// The skill on the share is taken only when the share says it belongs to
// the version of the installed program. A deploy that replaced the skill
// and has not written bin/VERSION yet (or stopped there) must not give this
// host the new skill with the old program.
func TestSelfUpdateLeavesSkillOfAnotherVersion(t *testing.T) {
	skillOf := func(te *testEnv) string {
		return readFile(t, filepath.Join(te.claudeDir, "skills", "claude-exchange", "SKILL.md"))
	}
	t.Run("deploy between the skill and bin/VERSION", func(t *testing.T) {
		te := newTestEnv(t)
		env := te.load(t)
		setVersion(t, "v2") // installed and bin/VERSION: v2
		installed(t, te, env)
		// The next version's skill is on the share already.
		writeFile(t, filepath.Join(te.share, "skill", "VERSION"), "v3\n")
		writeFile(t, filepath.Join(te.share, "skill", "claude-exchange", "SKILL.md"), skillText("v3"))
		if got, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || got != (Updated{}) {
			t.Fatalf("got %+v, %v; want nothing updated", got, err)
		}
		if skillOf(te) != skillText("v1") {
			t.Errorf("the installed skill was replaced by the skill of another version: %q", skillOf(te))
		}
		// The deploy finishes: program and skill follow together.
		writeFile(t, filepath.Join(te.share, "bin", "VERSION"), "v3\n")
		if got, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || !got.Skill || !got.Binary {
			t.Fatalf("after the deploy finished: %+v, %v", got, err)
		}
		if skillOf(te) != skillText("v3") {
			t.Errorf("skill after the deploy: %q", skillOf(te))
		}
	})
	t.Run("no skill version on the share", func(t *testing.T) {
		te := newTestEnv(t)
		env := te.load(t)
		setVersion(t, "v2")
		installed(t, te, env)
		must(t, os.Remove(filepath.Join(te.share, "skill", "VERSION")))
		if got, err := selfUpdate(env, env.LocalBin, "linux", "amd64"); err != nil || got != (Updated{}) {
			t.Fatalf("got %+v, %v; want nothing updated", got, err)
		}
	})
}
