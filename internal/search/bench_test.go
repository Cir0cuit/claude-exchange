package search

import (
	"bufio"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cir0cuit/claude-exchange/internal/core"
)

// benchCorpus writes about totalMB of transcripts in 40 sessions, with the
// usual mix of prompts, answers, tool calls, small results and the odd
// result of about 1 MB, and returns the number of bytes written.
func benchCorpus(b *testing.B, env *core.Env, totalMB int) int64 {
	b.Helper()
	words := strings.Fields("the a mount partition kernel start window panel session config value " +
		"error file path user system install module device driver build test output line read write " +
		"Fedora Windows shared memory transcript search result assistant query sync mirror hook")
	rng := rand.New(rand.NewPCG(1, 2))
	sentence := func(n int) string {
		var sb strings.Builder
		for i := range n {
			if i > 0 {
				sb.WriteByte(' ')
			}
			sb.WriteString(words[rng.IntN(len(words))])
		}
		return sb.String()
	}
	const sessions = 40
	perSession := int64(totalMB) << 20 / sessions
	var total int64
	dir := filepath.Join(env.ClaudeDir, "projects", "-home-u-bench")
	for s := range sessions {
		path := filepath.Join(dir, fmt.Sprintf("bench-%02d.jsonl", s))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			b.Fatal(err)
		}
		f, err := os.Create(path)
		if err != nil {
			b.Fatal(err)
		}
		w := bufio.NewWriterSize(f, 1<<20)
		var written int64
		for i := 0; written < perSession; i++ {
			var line string
			switch i % 7 {
			case 0:
				line = userLine(b, i, "/home/u/bench", sentence(30))
			case 1, 4:
				line = assistantLine(b, i, "/home/u/bench", text(sentence(120)))
			case 2:
				line = assistantLine(b, i, "/home/u/bench", toolUse("Bash", map[string]any{"command": sentence(15)}))
			case 3, 5:
				size := 400
				if rng.IntN(200) == 0 {
					size = 150_000 // about 1 MB
				}
				line = userLine(b, i, "/home/u/bench", []any{toolResult(sentence(size))})
			case 6:
				line = jsonLine(b, map[string]any{"type": "attachment", "attachment": sentence(60)})
			}
			n, _ := w.WriteString(line + "\n")
			written += int64(n)
		}
		if err := w.Flush(); err != nil {
			b.Fatal(err)
		}
		f.Close()
		setMtime(b, path, time.Date(2026, 12, 1, 0, s, 0, 0, time.UTC))
		total += written
	}
	return total
}

// BenchmarkRun100MB measures a full scan for a word that does not occur
// (every byte passes the pre-filter, nothing is decoded) and a search for a
// common word (decoding, with older files skipped once the limit is full).
func BenchmarkRun100MB(b *testing.B) {
	env := testEnv(b)
	size := benchCorpus(b, env, 100)
	for _, q := range []string{"ntfs3 zebra", "partition kernel"} {
		b.Run(strings.ReplaceAll(q, " ", "_"), func(b *testing.B) {
			b.SetBytes(size)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Run(env, Query{Text: q, In: []string{InTranscripts}}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
