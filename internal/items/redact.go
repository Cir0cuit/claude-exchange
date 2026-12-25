package items

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Cir0cuit/claude-exchange/internal/core/ojson"
)

// hiddenMark stands where a value was left out because it may be a secret.
const hiddenMark = "<hidden>"

// minSecretRun is the length from which a run of token characters is
// treated as a possible key or token.
const minSecretRun = 24

func isTokenChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return c == '+' || c == '/' || c == '_' || c == '=' || c == '-'
}

func isHexChar(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// Redact hides what may be a key, token or password in text meant for a
// list, a summary or the review page: every run of 24 or more characters of
// [A-Za-z0-9+/_=-] that holds both letters and digits (or is one long hex
// number) is replaced by "<hidden>", and so are the password of an address
// (scheme://user:password@host), the value of a parameter of an address
// whose name says it is a secret ("?token=…", "&api_key=…"), the value after
// Bearer or Basic, an AWS access key id (AKIA… or ASIA…, 20 characters) and
// a token with the first characters of GitLab, GitHub or Slack (glpat-,
// ghp_, github_pat_, xoxb-). Ordinary words, names and short values stay as
// they are.
func Redact(s string) string {
	return redact(s, false)
}

// maxPathWord is the longest part of a path that still reads as a word.
const maxPathWord = 16

// pathLike reports whether a run of token characters is a path made of
// words: it has a "/", and every part between two "/" is a short word of
// letters, "_" and "-" with at most three digits at its end ("dbus-1",
// "python3", "XDG_DATA_HOME"). A key or token does not look like that: its
// digits stand anywhere.
func pathLike(run string) bool {
	if !strings.Contains(run, "/") {
		return false
	}
	for _, word := range strings.Split(run, "/") {
		if len(word) > maxPathWord {
			return false
		}
		digits := 0
		for i := 0; i < len(word); i++ {
			c := word[i]
			switch {
			case c >= '0' && c <= '9':
				digits++
			case c == '+' || c == '=', digits > 0:
				return false // not a word, or a letter after a digit
			}
		}
		if digits > 3 || digits == len(word) && digits > 0 {
			return false
		}
	}
	return true
}

// redact is Redact; with keepPaths, a run that is a path made of words
// stays readable.
func redact(s string, keepPaths bool) string {
	s = redactPlaces(s)
	var sb strings.Builder
	changed := false
	for i := 0; i < len(s); {
		if !isTokenChar(s[i]) {
			j := i + 1
			for j < len(s) && !isTokenChar(s[j]) {
				j++
			}
			sb.WriteString(s[i:j])
			i = j
			continue
		}
		j := i
		letters, digits := false, false
		hexRun, longestHex := 0, 0
		for j < len(s) && isTokenChar(s[j]) {
			c := s[j]
			switch {
			case c >= '0' && c <= '9':
				digits = true
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
				letters = true
			}
			if isHexChar(c) {
				hexRun++
				longestHex = max(longestHex, hexRun)
			} else {
				hexRun = 0
			}
			j++
		}
		if j-i >= minSecretRun && (letters && digits || longestHex >= minSecretRun) && !(keepPaths && pathLike(s[i:j])) {
			sb.WriteString(hiddenMark)
			changed = true
		} else {
			sb.WriteString(s[i:j])
		}
		i = j
	}
	if !changed {
		return s
	}
	return sb.String()
}

// Words in the name of a setting, a member, a variable or a program argument
// that say its value is a secret. A name is first cut into its words, at "_",
// "-", "." and the like and at the capitals of a camelCase name, so that a
// word only counts as a whole: "API_TOKEN" and "apiToken" hold the word
// token; "MAX_THINKING_TOKENS", "author", "keybindingMode" and "MONKEY" hold
// no such word.
var (
	// secretWords count wherever they stand in the name.
	secretWords = map[string]bool{
		"token": true, "secret": true, "secrets": true, "password": true, "passwords": true, "passwd": true,
		"passphrase": true, "pwd": true, "credential": true, "credentials": true, "cred": true, "creds": true,
		"dsn": true, "cookie": true, "cookies": true, "bearer": true, "authorization": true, "apikey": true,
		"pgpass": true, "signature": true,
	}
	// secretLastWords count only as the last word of the name: "API_KEY",
	// "proxyAuth", "DB_PASS", "UNLOCK_PIN"; not "keyBindings", "awsAuthRefresh",
	// "passThrough" or "pinTabs".
	secretLastWords = map[string]bool{
		"key": true, "auth": true, "pass": true, "pin": true, "sig": true, "priv": true, "phrase": true,
	}
	// secretPairs are two words that name a secret together, wherever they
	// stand: "apiKeyHelper", "PRIVATE_KEY_FILE".
	secretPairs = map[string]bool{
		"apikey": true, "accesskey": true, "secretkey": true, "privatekey": true, "authkey": true,
		"accesstoken": true, "authtoken": true,
	}
	// secretEndings end a word that was written without a break:
	// "PGPASSWORD", "authtoken", "clientsecret".
	secretEndings = []string{"password", "passwd", "passphrase", "secret", "token", "apikey", "pwd"}
)

// nameWords cuts a name into its words, in lower case.
func nameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		digit := r >= '0' && r <= '9'
		if !letter && !digit {
			flush()
			continue
		}
		if upper := r >= 'A' && r <= 'Z'; upper && len(cur) > 0 {
			prev := cur[len(cur)-1]
			nextLower := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
			// "apiKey" breaks before K; "APIKey" breaks before K too.
			if prev >= 'a' && prev <= 'z' || prev >= '0' && prev <= '9' || prev >= 'A' && prev <= 'Z' && nextLower {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

// secretName reports whether a name says that its value is a secret.
func secretName(name string) bool {
	words := nameWords(name)
	for i, w := range words {
		if secretWords[w] || i == len(words)-1 && secretLastWords[w] {
			return true
		}
		if i+1 < len(words) && secretPairs[w+words[i+1]] {
			return true
		}
		for _, end := range secretEndings {
			if len(w) > len(end) && strings.HasSuffix(w, end) {
				return true
			}
		}
	}
	return false
}

// maxInline is the longest value shown inside a list line.
const maxInline = 60

// inlineValue gives the value v of the setting or member named key as
// compact JSON for a list line, or "" when that is longer than 60
// characters (the line then names the item without its value). A value
// whose key is the name of a secret (secretName) is printed as "<hidden>",
// inside nested objects too; true, false and null are never hidden. Strings
// that look like a token, the password of an address and the value after a
// program argument such as "--api-key" or "-u" are hidden whatever their
// key.
func inlineValue(key string, v any) string {
	data, err := ojson.MarshalCompact(redactValue(key, v))
	if err != nil {
		return ""
	}
	if utf8.RuneCount(data) > maxInline {
		return ""
	}
	return string(data)
}

// redactValue returns v with everything that may be a secret replaced by
// hiddenMark. key is the name v is stored under.
func redactValue(key string, v any) any {
	secret := secretName(key)
	switch t := v.(type) {
	case nil, bool:
		return t
	case string:
		if secret && t != "" {
			return hiddenMark
		}
		return Redact(t)
	case []any:
		if secret && len(t) > 0 {
			return hiddenMark
		}
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = redactValue("", x)
			// The value of a program argument such as "--api-key" or "-u"
			// is the next entry.
			if prev, ok := lastString(t, i); ok {
				if s, isStr := x.(string); isStr && s != "" {
					switch {
					case secretFlag(prev):
						out[i] = hiddenMark
					case userFlag(prev):
						out[i] = hideAfterColon(s)
					}
				}
			}
		}
		return out
	case *ojson.Object:
		if secret && t.Len() > 0 {
			return hiddenMark
		}
		out := ojson.NewObject()
		for _, k := range t.Keys() {
			x, _ := t.Get(k)
			out.Set(k, redactValue(k, x))
		}
		return out
	}
	if secret {
		return hiddenMark // a number under a secret name
	}
	return v
}

// lastString returns the entry before index i when it is a string.
func lastString(list []any, i int) (string, bool) {
	if i == 0 {
		return "", false
	}
	s, ok := list[i-1].(string)
	return s, ok
}

// secretFlag reports whether a program argument such as "--api-key" or
// "-password" names a secret that follows it.
func secretFlag(arg string) bool {
	name := strings.TrimLeft(arg, "-")
	return name != arg && !strings.ContainsAny(name, "= ") && secretName(name)
}

// userFlag reports whether a program argument is "-u" or "--user", which
// takes "user:password".
func userFlag(arg string) bool {
	return arg == "-u" || arg == "--user"
}

// hideAfterColon hides the password of "user:password".
func hideAfterColon(s string) string {
	if user, pw, ok := strings.Cut(s, ":"); ok && pw != "" {
		return user + ":" + hiddenMark
	}
	return s
}

// Forms in which a text names a secret next to its value. The run test of
// redact only finds values that look like a token; these find a short
// password by the name it is stored under or by the place it stands in.
var (
	// scheme://user:password@host (the password of an address)
	urlPasswordRE = regexp.MustCompile("([A-Za-z][A-Za-z0-9+.-]*://[^/\\s:@\"'`<>]*:)([^@/\\s\"'`]+)@")
	// ?token=value, &api_key=value (a parameter of an address), of any length
	secretQueryRE = regexp.MustCompile("([?&]([A-Za-z0-9_.\\[\\]-]+)=)[^&#\\s\"'`<>]+")
	// AKIA… or ASIA… and 16 capitals or digits (an AWS access key id)
	awsKeyIDRE = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)
	// A token that says what it is by its first characters (GitLab, GitHub,
	// Slack), also when it is short or holds no digit
	prefixedTokenRE = regexp.MustCompile(`\b(?:glpat-|gh[pousr]_|github_pat_|xox[abps]-)[A-Za-z0-9_-]{16,}`)
	// Bearer value, Basic value (a request header)
	secretBearerRE = regexp.MustCompile(`(?i)\b(bearer +)[A-Za-z0-9+/_=.~-]{8,}`)
	secretBasicRE  = regexp.MustCompile(`(?i)\b(basic +)([A-Za-z0-9+/]{8,}={0,2})`)
	// "API_KEY": "value", "PIN": 1234 (a member of a JSON object, on one line)
	secretMemberRE = regexp.MustCompile(`("([^"\n]*)"\s*:\s*)("(?:[^"\\\n]|\\.)+"|-?[0-9][0-9.eE+-]*)`)
	// API_KEY=value (an environment variable, in capitals)
	secretEnvRE = regexp.MustCompile(`\b(([A-Z][A-Z0-9_]*)=)[^\s"',;]+`)
	// --api-key value, --api-key=value (a program argument)
	secretFlagRE = regexp.MustCompile(`((?:^|[\s"'(\[=])(--?[A-Za-z0-9][A-Za-z0-9_-]*)(?:=| +))[^\s"',;-][^\s"',;]*`)
	// -u user:password, --user user:password
	secretUserRE = regexp.MustCompile(`((?:^|[\s"'(\[])(?:-u|--user)(?:=| +)[^\s:"',;]+:)[^\s"',;]+`)
	// name = "value", name: 'value' (a line of a config file or a text)
	secretQuotedRE = regexp.MustCompile("(\\b([A-Za-z][A-Za-z0-9_.-]*)\\s*[:=]\\s*)(\"[^\"\\n]+\"|'[^'\\n]+')")
	// X-Api-Key: value, password: value (not quoted)
	secretPlainRE = regexp.MustCompile("(\\b([A-Za-z][A-Za-z0-9_.-]*)\\s*[:=]\\s*)([^\\s\"',;`]+)")
	// Authorization: value, Authorization: Scheme value
	secretAuthRE = regexp.MustCompile("(?i)(\\b(?:proxy-)?authorization\\s*[:=]\\s*(?:(?:basic|bearer|token|digest|negotiate|apikey)\\s+)?)([^\\s\"',;`]+)")
	// "--api-key", alone on its line: the next line holds the value
	flagLineRE   = regexp.MustCompile(`^[-+ ]?\s*"(--?[A-Za-z0-9][A-Za-z0-9_-]*)",?\s*$`)
	stringLineRE = regexp.MustCompile(`^([-+ ]?\s*)"((?:[^"\\]|\\.)*)"(,?\s*)$`)
)

// plainSecretNames are the single words after which a value that is not
// quoted is hidden ("password: hunter2"). Words such as key and token are
// left out: "key: value" is ordinary text. A name of several words
// ("X-Api-Key", "db_pass") is judged by secretName.
var plainSecretNames = map[string]bool{
	"password": true, "passwd": true, "passphrase": true, "pwd": true, "apikey": true, "dsn": true,
}

// encodedLooking reports whether the word after "Basic" is a credential and
// not an ordinary word: it holds a digit, "+", "/" or "=", or a capital
// after a small letter.
func encodedLooking(w string) bool {
	for i := 0; i < len(w); i++ {
		c := w[i]
		switch {
		case c >= '0' && c <= '9', c == '+', c == '/', c == '=':
			return true
		case c >= 'A' && c <= 'Z' && i > 0 && w[i-1] >= 'a' && w[i-1] <= 'z':
			return true
		}
	}
	return false
}

// redactPlaces hides, in one line, the secrets that are known by where they
// stand or by their shape: the password of an address, the value of a
// parameter whose name says it is a secret, the value after Bearer or Basic,
// an AWS access key id and a token with well-known first characters.
func redactPlaces(s string) string {
	if strings.Contains(s, "://") {
		s = urlPasswordRE.ReplaceAllString(s, "${1}"+hiddenMark+"@")
	}
	if strings.Contains(s, "=") && strings.ContainsAny(s, "?&") {
		s = replaceNamed(secretQueryRE, s, secretName)
	}
	if strings.Contains(s, "AKIA") || strings.Contains(s, "ASIA") {
		s = awsKeyIDRE.ReplaceAllString(s, hiddenMark)
	}
	if strings.Contains(s, "glpat-") || strings.Contains(s, "_") && strings.Contains(s, "gh") || strings.Contains(s, "xox") {
		s = prefixedTokenRE.ReplaceAllString(s, hiddenMark)
	}
	if len(s) >= 12 {
		l := strings.ToLower(s)
		if strings.Contains(l, "bearer ") {
			s = secretBearerRE.ReplaceAllString(s, "${1}"+hiddenMark)
		}
		if strings.Contains(l, "basic ") {
			s = secretBasicRE.ReplaceAllStringFunc(s, func(m string) string {
				sub := secretBasicRE.FindStringSubmatch(m)
				if !encodedLooking(sub[2]) {
					return m
				}
				return sub[1] + hiddenMark
			})
		}
	}
	return s
}

// replaceNamed replaces, in every match of re, the part after group 1 by
// the hidden mark when keep reports true for the name in group 2.
func replaceNamed(re *regexp.Regexp, s string, secret func(name string) bool) string {
	return re.ReplaceAllStringFunc(s, func(m string) string {
		sub := re.FindStringSubmatch(m)
		if !secret(sub[2]) {
			return m
		}
		rest := m[len(sub[1]):]
		switch {
		case len(rest) >= 2 && (rest[0] == '"' || rest[0] == '\''):
			return sub[1] + rest[:1] + hiddenMark + rest[len(rest)-1:]
		}
		return sub[1] + hiddenMark
	})
}

// RedactDetail prepares the full text, the definition or the diff of the
// item id for a place the user reads on screen (the review page). On top of
// Redact it hides values by the name they are stored under: members of JSON
// objects, environment variables, program arguments, request headers and
// lines of the form name = value whose name says key, token, secret,
// password, passphrase, PIN or the like. The value of a setting with such a
// name is hidden as a whole. Unlike Redact it leaves a path made of words
// readable ("$XDG_DATA_HOME/dbus-1/services"): the user reads this text to
// decide. The text is for reading only; what is applied is always the real
// content.
func RedactDetail(id, text string) string {
	if kind, key, _ := strings.Cut(id, ":"); kind == KindSetting && secretName(lastKeyPart(key)) {
		switch strings.TrimSpace(text) {
		case "", "true", "false", "null", `""`, "[]", "{}":
			return text
		}
		return hiddenMark
	}
	lines := strings.Split(text, "\n")
	prevFlag, removedFlag := "", ""
	for i, line := range lines {
		// In a diff, the value that was added stands after the one that was
		// removed, not after the flag they both belong to.
		switch {
		case strings.HasPrefix(line, "-"):
			if prevFlag != "" {
				removedFlag = prevFlag
			}
		case strings.HasPrefix(line, "+") && prevFlag == "":
			prevFlag, removedFlag = removedFlag, ""
		default:
			removedFlag = ""
		}
		if prevFlag != "" {
			if m := stringLineRE.FindStringSubmatch(line); m != nil && m[2] != "" {
				switch {
				case secretFlag(prevFlag):
					line = m[1] + `"` + hiddenMark + `"` + m[3]
				case userFlag(prevFlag):
					line = m[1] + `"` + hideAfterColon(m[2]) + `"` + m[3]
				}
			}
		}
		prevFlag = ""
		if m := flagLineRE.FindStringSubmatch(line); m != nil {
			prevFlag = m[1]
		}
		line = replaceNamed(secretMemberRE, line, secretName)
		line = replaceNamed(secretEnvRE, line, secretName)
		line = replaceNamed(secretFlagRE, line, secretFlag)
		line = secretUserRE.ReplaceAllString(line, "${1}"+hiddenMark)
		line = secretAuthRE.ReplaceAllString(line, "${1}"+hiddenMark)
		line = replaceNamed(secretQuotedRE, line, secretName)
		line = replaceNamed(secretPlainRE, line, func(name string) bool {
			if plainSecretNames[strings.ToLower(name)] {
				return true
			}
			return strings.ContainsAny(name, "_-.") && !strings.HasPrefix(name, "-") && secretName(name)
		})
		lines[i] = redact(line, true)
	}
	return strings.Join(lines, "\n")
}

// HiddenMark is what stands in a text where Redact or RedactDetail left a
// value out.
const HiddenMark = hiddenMark
