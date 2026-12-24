package search

import (
	"bufio"
	"bytes"
	"io"
	"regexp/syntax"
	"strings"
)

// lineReader reads lines of any length. A line that fits the buffer is
// returned without copying; a longer one is assembled in a reusable slice.
// The returned slice is only valid until the next call.
type lineReader struct {
	r    *bufio.Reader
	long []byte
	off  int64 // offset of the next line
	num  int   // number of the line last returned, 1-based
}

func newLineReader() *lineReader {
	return &lineReader{r: bufio.NewReaderSize(nil, 256<<10)}
}

func (lr *lineReader) reset(r io.Reader) {
	lr.r.Reset(r)
	lr.off, lr.num = 0, 0
	if cap(lr.long) > 64<<20 {
		lr.long = nil // do not keep a huge buffer alive after one giant line
	}
}

// next returns the next line without its line ending, the offset where it
// starts and its raw length including the ending. At the end it returns
// io.EOF.
func (lr *lineReader) next() (line []byte, off int64, raw int, err error) {
	off = lr.off
	frag, err := lr.r.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		lr.long = append(lr.long[:0], frag...)
		for err == bufio.ErrBufferFull {
			frag, err = lr.r.ReadSlice('\n')
			lr.long = append(lr.long, frag...)
		}
		frag = lr.long
	}
	if err != nil && err != io.EOF {
		return nil, off, 0, err
	}
	if len(frag) == 0 {
		return nil, off, 0, io.EOF
	}
	lr.off += int64(len(frag))
	lr.num++
	return trimEOL(frag), off, len(frag), nil
}

func trimEOL(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	if n := len(b); n > 0 && b[n-1] == '\r' {
		b = b[:n-1]
	}
	return b
}

// prefilter is the cheap byte test run on raw JSONL lines before any JSON
// decoding. It looks for one literal, ASCII case-insensitively, that every
// real match must contain in its JSON-encoded form. It never rejects a line
// that could match; it may accept lines that do not.
type prefilter struct {
	needle []byte // lower-case ASCII; empty accepts everything
	anchor int    // position in needle of the byte located with IndexByte
	lo, up byte   // the anchor byte in both cases
}

// jsonSafe reports whether c appears verbatim inside a JSON string whatever
// the encoder: printable ASCII except the quote, the backslash and the
// characters some encoders escape as \u003c etc.
func jsonSafe(c byte) bool {
	return c >= 0x20 && c < 0x7f && c != '"' && c != '\\' && c != '<' && c != '>' && c != '&'
}

// longestSafeRun returns the longest substring of s made of jsonSafe bytes.
func longestSafeRun(s string) string {
	best, start := "", -1
	for i := 0; i <= len(s); i++ {
		if i < len(s) && jsonSafe(s[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && i-start > len(best) {
			best = s[start:i]
		}
		start = -1
	}
	return best
}

// rarity ranks bytes so the anchor is a byte that occurs seldom in
// transcripts; higher is rarer.
func rarity(c byte) int {
	const freq = "etaoinsrhldcumfpgwybvkxjqz" // most to least frequent
	switch {
	case c >= 'a' && c <= 'z':
		return 10 + strings.IndexByte(freq, c)
	case c >= 'A' && c <= 'Z':
		return 10 + strings.IndexByte(freq, c+'a'-'A')
	case c == ' ' || c == ':' || c == ',' || c == '{' || c == '}' || c == '[' || c == ']':
		return 0
	case c >= '0' && c <= '9':
		return 25
	case c == '-' || c == '_' || c == '.' || c == '/':
		return 15
	default:
		return 30
	}
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func upperASCII(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - ('a' - 'A')
	}
	return c
}

func newPrefilter(literal string) *prefilter {
	lit := longestSafeRun(literal)
	p := &prefilter{needle: make([]byte, len(lit))}
	best := -1
	for i := 0; i < len(lit); i++ {
		p.needle[i] = lowerASCII(lit[i])
		if r := rarity(lit[i]); r > best {
			best, p.anchor = r, i
		}
	}
	if len(lit) > 0 {
		p.lo, p.up = p.needle[p.anchor], upperASCII(p.needle[p.anchor])
	}
	return p
}

// match reports whether b may contain a match.
func (p *prefilter) match(b []byte) bool {
	n := len(p.needle)
	if n == 0 {
		return true
	}
	if len(b) < n {
		return false
	}
	// hay[k] == b[k+anchor]; a hit of the anchor at k means the needle
	// would start at b[k].
	hay := b[p.anchor : len(b)-n+p.anchor+1]
	if p.lo == p.up {
		for base := 0; base < len(hay); {
			j := bytes.IndexByte(hay[base:], p.lo)
			if j < 0 {
				return false
			}
			k := base + j
			if p.equalAt(b, k) {
				return true
			}
			base = k + 1
		}
		return false
	}
	// Two independent IndexByte scans, each only advanced when consumed, so
	// a common upper-case variant does not slow down the lower-case one.
	nextLo, nextUp := -2, -2 // -2: not looked up yet, -1: none left
	for base := 0; base < len(hay); {
		if nextLo != -1 && nextLo < base {
			nextLo = indexFrom(hay, base, p.lo)
		}
		if nextUp != -1 && nextUp < base {
			nextUp = indexFrom(hay, base, p.up)
		}
		k := nextLo
		if k < 0 || (nextUp >= 0 && nextUp < k) {
			k = nextUp
		}
		if k < 0 {
			return false
		}
		if p.equalAt(b, k) {
			return true
		}
		base = k + 1
	}
	return false
}

func indexFrom(b []byte, from int, c byte) int {
	if j := bytes.IndexByte(b[from:], c); j >= 0 {
		return from + j
	}
	return -1
}

func (p *prefilter) equalAt(b []byte, k int) bool {
	w := b[k : k+len(p.needle)]
	for i, c := range p.needle {
		if lowerASCII(w[i]) != c {
			return false
		}
	}
	return true
}

// requiredLiteral returns a literal every match of the regular expression
// must contain, or "" when none can be derived cheaply.
func requiredLiteral(expr string) string {
	re, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return ""
	}
	return string(literalOf(re.Simplify()))
}

func literalOf(re *syntax.Regexp) []rune {
	switch re.Op {
	case syntax.OpLiteral:
		return re.Rune
	case syntax.OpCapture, syntax.OpPlus:
		return literalOf(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return literalOf(re.Sub[0])
		}
	case syntax.OpConcat:
		var best []rune
		for _, sub := range re.Sub {
			// Compare by usable needle length, not rune count.
			if l := literalOf(sub); len(longestSafeRun(string(l))) > len(longestSafeRun(string(best))) {
				best = l
			}
		}
		return best
	}
	return nil
}
