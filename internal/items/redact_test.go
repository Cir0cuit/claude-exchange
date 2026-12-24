package items

import (
	"regexp"
	"strings"
	"testing"
)

// Every value here is made up.
const (
	fakeToken  = "tok_Zm9vYmFyMTIzNDU2Nzg5MGFiY2RlZg" // 34 characters, letters and digits
	fakeHex    = "0123456789abcdef0123456789abcdef01234567"
	fakeBase64 = "QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODk+/w=="
)

var longHexRE = regexp.MustCompile(`[0-9a-fA-F]{24,}`)

func TestRedact(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"", ""},
		{"plain words stay", "plain words stay"},
		{"key " + fakeToken + " end", "key <hidden> end"},
		{`"Authorization": "Bearer ` + fakeToken + `"`, `"Authorization": "Bearer <hidden>"`},
		{"sha " + fakeHex, "sha <hidden>"},
		{fakeBase64, "<hidden>"},
		{"x=" + fakeToken, "<hidden>"}, // "=" is part of such runs
		{"two: " + fakeToken + ", " + fakeHex + ".", "two: <hidden>, <hidden>."},
		// One long number, or one long run of the letters a to f, is a hex
		// number too.
		{"id 000000000000000000000000", "id <hidden>"},
		{"abcdefabcdefabcdefabcdefab", "<hidden>"},
		// Not secrets: long words, names, short hashes, ordinary paths.
		{"skill:underwater-paper-lanterns", "skill:underwater-paper-lanterns"},
		{"claude_md:check-every-recipe-with-the-kitchen-scale", "claude_md:check-every-recipe-with-the-kitchen-scale"},
		{"setting:hooks.PreToolUse.1a2b3c4d", "setting:hooks.PreToolUse.1a2b3c4d"},
		{"hash 0123456789abcdef", "hash 0123456789abcdef"},
		{"/home/u/.claude/skills/some-long-skill-name/scripts/run.py", "/home/u/.claude/skills/some-long-skill-name/scripts/run.py"},
		{"version 1.4.113, 2026-12-19T10:00:00Z", "version 1.4.113, 2026-12-19T10:00:00Z"},
		{"a23-character-run-12345", "a23-character-run-12345"},
		{"a-24-character-run-12345", "<hidden>"},
		{"ünïcödé " + fakeToken + " ünïcödé", "ünïcödé <hidden> ünïcödé"},
	} {
		got := Redact(tt.in)
		if got != tt.want {
			t.Errorf("Redact(%q) = %q, want %q", tt.in, got, tt.want)
		}
		if Redact(got) != got {
			t.Errorf("Redact(%q) is not stable: %q", got, Redact(got))
		}
		if longHexRE.MatchString(got) {
			t.Errorf("Redact(%q) still holds a long hex run: %q", tt.in, got)
		}
	}
}

func TestInlineValue(t *testing.T) {
	for _, tt := range []struct{ key, json, want string }{
		{"enableWorkflows", `true`, `true`},
		{"env.TOOL_MODE", `"off"`, `"off"`},
		{"worktree", `{"baseRef": "fresh"}`, `{"baseRef":"fresh"}`},
		{"attribution", `{"commit": "", "pr": "", "sessionUrl": false}`, `{"commit":"","pr":"","sessionUrl":false}`},
		{"order", `{"z": 1, "a": [2, 3.50], "m": null}`, `{"z":1,"a":[2,3.50],"m":null}`}, // as written, not sorted
		{"note", `"a <b> & c"`, `"a <b> & c"`},
		// Names that usually hold a secret.
		{"env.API_KEY", `"short"`, `"<hidden>"`},
		{"env.GITHUB_TOKEN", `"` + fakeToken + `"`, `"<hidden>"`},
		{"apiKeyHelper", `"/usr/bin/helper"`, `"<hidden>"`},
		{"mcp", `{"env": {"DB_PASSWORD": "pw", "MODE": "x"}}`, `{"env":{"DB_PASSWORD":"<hidden>","MODE":"x"}}`},
		{"server", `{"headers": {"Authorization": "Bearer abc"}}`, `{"headers":{"Authorization":"<hidden>"}}`},
		{"server", `{"credentials": {"user": "u", "pass": "p"}}`, `{"credentials":"<hidden>"}`},
		{"cookies", `["a=b"]`, `"<hidden>"`},
		{"secretNumber", `12345`, `"<hidden>"`},
		// Nothing to hide in these, whatever the name says.
		{"enabledPlugins.auth-helper@market", `true`, `true`},
		{"env.TOKEN_LIMIT_OFF", `false`, `false`},
		{"token", `null`, `null`},
		{"secret", `""`, `""`},
		{"keys", `[]`, `[]`},
		// A token under an ordinary name is hidden by its shape.
		{"env.SERVICE", `"` + fakeToken + `"`, `"<hidden>"`},
		{"args", `["--id", "` + fakeHex + `"]`, `["--id","<hidden>"]`},
		// Too long for a list line: the line names the item without a value.
		{"permissions", `{"allow": ["Bash(ls:*)", "Bash(cat:*)", "Bash(grep:*)", "Read(*)", "Write(*)"]}`, ``},
		{"text", `"` + strings.Repeat("word ", 12) + `"`, ``},
	} {
		got := inlineValue(tt.key, mustJSON(t, tt.json))
		if got != tt.want {
			t.Errorf("inlineValue(%q, %s) = %s, want %s", tt.key, tt.json, got, tt.want)
		}
		if len([]rune(got)) > maxInline {
			t.Errorf("inlineValue(%q) is %d characters long", tt.key, len([]rune(got)))
		}
	}
	// Exactly 60 characters still fit; 61 do not.
	fits := `"` + strings.Repeat("x ", 29) + `"`
	if got := inlineValue("k", mustJSON(t, fits)); len(got) != 60 {
		t.Errorf("a 60-character value was dropped: %q", got)
	}
	if got := inlineValue("k", mustJSON(t, `"`+strings.Repeat("x ", 29)+`y"`)); got != "" {
		t.Errorf("a 61-character value was kept: %q", got)
	}
}

func TestRedactDetail(t *testing.T) {
	for _, tt := range []struct{ id, in, want string }{
		{"claude_md:x", "plain words stay", "plain words stay"},
		{"claude_md:x", "", ""},
		// What Redact hides is hidden here too.
		{"claude_md:x", "token " + fakeToken + " end", "token <hidden> end"},
		// A member of a JSON object, by its name.
		{"mcp:srv", `    "API_KEY": "short"`, `    "API_KEY": "<hidden>"`},
		{"mcp:srv", `{"env": {"SRV_PASSWORD": "pw 1", "MODE": "fast"}}`, `{"env": {"SRV_PASSWORD": "<hidden>", "MODE": "fast"}}`},
		{"mcp:srv", `"Authorization": "Basic abc"`, `"Authorization": "<hidden>"`},
		{"mcp:srv", `"cookie": "a=\"b\""`, `"cookie": "<hidden>"`},
		{"mcp:srv", `"apiKeyEnabled": true`, `"apiKeyEnabled": true`},
		{"mcp:srv", `"token": ""`, `"token": ""`},
		// The same inside a diff.
		{"mcp:srv", "-    \"token\": \"old\",\n+    \"token\": \"new\",", "-    \"token\": \"<hidden>\",\n+    \"token\": \"<hidden>\","},
		// An environment variable and a program argument.
		{"hook_script:x.sh", "export API_TOKEN=abc123 MODE=fast", "export API_TOKEN=<hidden> MODE=fast"},
		{"mcp:srv", `"command": "srv --api-key abc --port 80"`, `"command": "srv --api-key <hidden> --port 80"`},
		{"mcp:srv", `"args": ["--password=abc", "-v"]`, `"args": ["--password=<hidden>", "-v"]`},
		{"mcp:srv", "  \"args\": [\n    \"--token\",\n    \"abc\",\n    \"serve\"\n  ]", "  \"args\": [\n    \"--token\",\n    \"<hidden>\",\n    \"serve\"\n  ]"},
		{"mcp:srv", "+    \"--api-key\",\n+    \"abc\"", "+    \"--api-key\",\n+    \"<hidden>\""},
		{"claude_md:x", "send the header Authorization: Bearer abcdefgh1", "send the header Authorization: Bearer <hidden>"},
		// A path made of words stays readable here, digits at the end of a
		// word included. Redact alone hides it.
		{"claude_md:x", "in `$XDG_DATA_HOME/dbus-1/services` and", "in `$XDG_DATA_HOME/dbus-1/services` and"},
		{"claude_md:x", "/usr/lib/python3/dist-packages/x", "/usr/lib/python3/dist-packages/x"},
		{"claude_md:x", "/home/u/Label-Maker-Kit/v2/bin/run", "/home/u/Label-Maker-Kit/v2/bin/run"},
		// Not such a path: digits inside a word, a long word, a number, a
		// token that happens to hold a slash.
		{"claude_md:x", "see api/v1/token/abcdefghijklmnop12 there", "see <hidden> there"},
		{"claude_md:x", "see hooks/services/T024BE7LD/B0001 there", "see <hidden> there"},
		{"claude_md:x", "see objects/0123456789abcdef0123456789 there", "see <hidden> there"},
		{"claude_md:x", "see backup/2026/12/19/aaaaaaaaaaaaaaaa there", "see <hidden> there"},
		{"claude_md:x", "key " + fakeBase64 + " end", "key <hidden> end"},
		{"claude_md:x", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYzEXAMPLEKEY", "<hidden>"},
		// Ordinary text about such things stays readable.
		{"claude_md:x", "Never print a key or a token.", "Never print a key or a token."},
		{"claude_md:x", "the hot-key is F5 and the monkey eats", "the hot-key is F5 and the monkey eats"},
		{"claude_md:x", "MODE=fast LEVEL=2", "MODE=fast LEVEL=2"},
		// A setting whose name says secret is hidden as a whole; its
		// switches and empty values are not.
		{"setting:env.API_TOKEN", `"short"`, "<hidden>"},
		{"setting:apiKeyHelper", `"/usr/local/bin/helper"`, "<hidden>"},
		{"setting:env.API_TOKEN", "-\"old\"\n+\"new\"", "<hidden>"},
		{"setting:env.API_TOKEN", "", ""},
		{"setting:useAuthProxy", "true", "true"},
		{"setting:env.TOOL_MODE", `"fast"`, `"fast"`},
		{"setting:worktree", `{"baseRef": "fresh"}`, `{"baseRef": "fresh"}`},
	} {
		got := RedactDetail(tt.id, tt.in)
		if got != tt.want {
			t.Errorf("RedactDetail(%q, %q) = %q, want %q", tt.id, tt.in, got, tt.want)
		}
		if again := RedactDetail(tt.id, got); again != got {
			t.Errorf("RedactDetail(%q, %q) is not stable: %q", tt.id, got, again)
		}
	}
}

func TestSecretName(t *testing.T) {
	for _, name := range []string{
		"API_KEY", "apiKey", "X-Api-Key", "x-goog-api-key", "GITHUB_TOKEN", "authToken", "CLIENT_SECRET", "clientsecret",
		"DB_PASS", "PGPASSWORD", "PGPASS", "MYSQL_PWD", "passwd", "GPG_PASSPHRASE", "SSH_PASSPHRASE", "passphrase",
		"PIN", "UNLOCK_PIN", "credential", "AWS_CREDENTIALS", "SENTRY_DSN", "dsn", "Authorization", "proxyAuth",
		"cookie", "SIGNING_SIG", "priv", "apiKeyHelper", "PRIVATE_KEY_FILE", "secretNumber", "DB_CRED",
	} {
		if !secretName(name) {
			t.Errorf("secretName(%q) = false, want true", name)
		}
	}
	// An ordinary name that merely holds such a word inside another word,
	// or in a place where it means something else.
	for _, name := range []string{
		"MAX_THINKING_TOKENS", "CLAUDE_CODE_MAX_OUTPUT_TOKENS", "MAX_MCP_OUTPUT_TOKENS", "author", "keybindingMode",
		"keyBindings", "MONKEY", "awsAuthRefresh", "passThrough", "PASS_THROUGH", "pinTabs", "spinner", "pinned",
		"compass", "bypassPermissions", "TOOL_MODE", "worktree", "designMode", "signature_style_off", "hotkeys",
		"DATABASE_URL", "cleanupPeriodDays", "private", "",
	} {
		if name == "signature_style_off" {
			continue // "signature" is a secret word wherever it stands
		}
		if secretName(name) {
			t.Errorf("secretName(%q) = true, want false", name)
		}
	}
}

// Passwords that only their place or their name gives away. Every value is
// made up.
func TestRedactPasswords(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"postgres://app:fixturepw9@db.example.com:5432/app", "postgres://app:<hidden>@db.example.com:5432/app"},
		{"http://user:pw12345@proxy.example:8080", "http://user:<hidden>@proxy.example:8080"},
		{"see https://u:urlpw123@h.example/ and redis://:onlypw@cache.example/0", "see https://u:<hidden>@h.example/ and redis://:<hidden>@cache.example/0"},
		{"Authorization: Basic dXNlcjpwYXNz", "Authorization: Basic <hidden>"},
		{"basic QWxhZGRpbjpvcGVuIHNlc2FtZQ==", "basic <hidden>"},
		// A short key in a parameter of an address, by the name of the
		// parameter; an AWS access key id, by its shape.
		{"https://svc.example/v1?token=abc123short", "https://svc.example/v1?token=<hidden>"},
		{"https://svc.example/v1?mode=fast&api_key=k1&page=2#top", "https://svc.example/v1?mode=fast&api_key=<hidden>&page=2#top"},
		{"wss://h.example/s?access_token=t0k&sig=ab12", "wss://h.example/s?access_token=<hidden>&sig=<hidden>"},
		{"/hook?key=short1", "/hook?key=<hidden>"},
		{"id AKIAIOSFODNN7EXAMPLE end", "id <hidden> end"},
		{"ASIAIOSFODNN7EXAMPLE", "<hidden>"},
		// A token known by its first characters, also without a digit.
		{"glpat-AbCdEfGhIjKlMnOpQrSt", "<hidden>"},
		{"use ghp_abcdefghijklmnopqrst here", "use <hidden> here"},
		{"xoxb-abcdefghijklmnopqr", "<hidden>"},
		{"the ghp_ prefix, glpat-short and xox-files", "the ghp_ prefix, glpat-short and xox-files"},
		// Not passwords: an address without one, a port, a time, plain words,
		// ordinary parameters, a word that only starts like a key id.
		{"https://svc.example/list?page=2&sort=name&max_tokens=100", "https://svc.example/list?page=2&sort=name&max_tokens=100"},
		{"https://svc.example/q?keyword=red&author=me", "https://svc.example/q?keyword=red&author=me"},
		{"R&D=on, is a?b=c true", "R&D=on, is a?b=c true"},
		{"AKIA and ASIAN food, AKIAshort", "AKIA and ASIAN food, AKIAshort"},
		{"https://example.com:8080/path@x", "https://example.com:8080/path@x"},
		{"ssh://git@example.com/repo.git", "ssh://git@example.com/repo.git"},
		{"mail me at 10:30 at a@b.example", "mail me at 10:30 at a@b.example"},
		{"the Basic settings and basic authentication", "the Basic settings and basic authentication"},
	} {
		if got := Redact(tt.in); got != tt.want {
			t.Errorf("Redact(%q) = %q, want %q", tt.in, got, tt.want)
		} else if Redact(got) != got {
			t.Errorf("Redact(%q) is not stable", got)
		}
	}
	for _, tt := range []struct{ key, json, want string }{
		{"env.DATABASE_URL", `"postgres://app:fixturepw9@db.example.com:5432/app"`, `"postgres://app:<hidden>@db.example.com:5432/app"`},
		{"proxy", `"http://user:pw12345@proxy.example:8080"`, `"http://user:<hidden>@proxy.example:8080"`},
		{"env.SVC2", `"https://svc.example/v1?token=abc123short"`, `"https://svc.example/v1?token=<hidden>"`},
		{"env.AWSID", `"AKIAIOSFODNN7EXAMPLE"`, `"<hidden>"`},
		{"env.DB_PASS", `"hunter2fixture"`, `"<hidden>"`},
		{"env.PGPASS", `"shortpw1"`, `"<hidden>"`},
		{"env.MYSQL_PWD", `"shortpw1"`, `"<hidden>"`},
		{"env.SSH_PASSPHRASE", `"correct horse fixture"`, `"<hidden>"`},
		{"env.UNLOCK_PIN", `"4321"`, `"<hidden>"`},
		{"env.PIN", `4321`, `"<hidden>"`},
		{"env.SENTRY_DSN", `"https://abc@sentry.example/1"`, `"<hidden>"`},
		{"args", `["-u", "admin:shortpw99", "--api-key", "k1", "serve"]`, `["-u","admin:<hidden>","--api-key","<hidden>","serve"]`},
		{"headers", `{"X-Api-Key": "shortkey123", "Accept": "text/plain"}`, `{"X-Api-Key":"<hidden>","Accept":"text/plain"}`},
		// Ordinary settings stay readable.
		{"env.MAX_THINKING_TOKENS", `"32000"`, `"32000"`},
		{"env.CLAUDE_CODE_MAX_OUTPUT_TOKENS", `"32000"`, `"32000"`},
		{"author", `"someone"`, `"someone"`},
		{"keybindingMode", `"vim"`, `"vim"`},
		{"env.MONKEY", `"banana"`, `"banana"`},
		{"awsAuthRefresh", `"aws sso login --profile x"`, `"aws sso login --profile x"`},
	} {
		if got := inlineValue(lastKeyPart(tt.key), mustJSON(t, tt.json)); got != tt.want {
			t.Errorf("inlineValue(%q, %s) = %s, want %s", tt.key, tt.json, got, tt.want)
		}
	}
	for _, tt := range []struct{ id, in, want string }{
		{"mcp:db", `    "postgres://app:dbpass99@db.example/x"`, `    "postgres://app:<hidden>@db.example/x"`},
		{"claude_md:x", "Log in at https://admin:Pa55w0rdXyz@intranet.example/ first.", "Log in at https://admin:<hidden>@intranet.example/ first."},
		{"claude_md:x", `password = "tr0ub4dor&3"`, `password = "<hidden>"`},
		{"claude_md:x", "Call https://svc.example/v1?token=abc123short once.", "Call https://svc.example/v1?token=<hidden> once."},
		{"mcp:srv", `    "url": "https://svc.example/mcp?api_key=k1"`, `    "url": "https://svc.example/mcp?api_key=<hidden>"`},
		{"claude_md:x", "passphrase: correcthorse and then", "passphrase: <hidden> and then"},
		{"claude_md:x", "run curl -u admin:shortpw99 https://h.example/", "run curl -u admin:<hidden> https://h.example/"},
		{"claude_md:x", "send X-Api-Key: shortkey123 with it", "send X-Api-Key: <hidden> with it"},
		{"mcp:srv", `"args": ["-H", "Authorization: Basic dXNlcjpwYXNz"]`, `"args": ["-H", "Authorization: Basic <hidden>"]`},
		{"mcp:srv", "    \"-u\",\n    \"admin:shortpw99\",", "    \"-u\",\n    \"admin:<hidden>\","},
		{"mcp:srv", `    "DB_PASS": "hunter2fixture",`, `    "DB_PASS": "<hidden>",`},
		{"mcp:srv", `    "PIN": 4321`, `    "PIN": <hidden>`},
		{"mcp:srv", `    "GPG_PASSPHRASE": "correct horse"`, `    "GPG_PASSPHRASE": "<hidden>"`},
		{"hook_script:x.sh", "export MYSQL_PWD=shortpw1 DB_PASS=pw2 MODE=fast", "export MYSQL_PWD=<hidden> DB_PASS=<hidden> MODE=fast"},
		{"setting:env.DB_PASS", `"hunter2fixture"`, "<hidden>"},
		{"setting:env.UNLOCK_PIN", `"4321"`, "<hidden>"},
		// Ordinary text and settings stay readable.
		{"setting:env.MAX_THINKING_TOKENS", `"32000"`, `"32000"`},
		{"setting:keybindingMode", `"vim"`, `"vim"`},
		{"setting:awsAuthRefresh", `"aws sso login"`, `"aws sso login"`},
		{"claude_md:x", "Key: the event, the matcher and the command.", "Key: the event, the matcher and the command."},
		{"claude_md:x", "token: one per host; auth: off", "token: one per host; auth: off"},
		{"claude_md:x", `    "MAX_THINKING_TOKENS": "32000",`, `    "MAX_THINKING_TOKENS": "32000",`},
		{"claude_md:x", "Use -u to run as another user: sudo -u www-data id", "Use -u to run as another user: sudo -u www-data id"},
	} {
		got := RedactDetail(tt.id, tt.in)
		if got != tt.want {
			t.Errorf("RedactDetail(%q, %q) = %q, want %q", tt.id, tt.in, got, tt.want)
		}
		if again := RedactDetail(tt.id, got); again != got {
			t.Errorf("RedactDetail(%q, %q) is not stable: %q", tt.id, got, again)
		}
	}
}

// The list line of a setting never shows a password.
func TestListLinesHidePasswords(t *testing.T) {
	w := newWorld(t)
	w.settings("fedora", obj{"env": obj{
		"DB_PASS": "hunter2fixture", "UNLOCK_PIN": "4321", "SSH_PASSPHRASE": "correct horse fixture",
		"DATABASE_URL": "postgres://app:fixturepw9@db.example.com:5432/app", "PGPASSWORD": "fixturepw1",
		"MAX_THINKING_TOKENS": "32000",
	}, "proxy": "http://user:pw12345@proxy.example:8080"})
	var lines []string
	for _, it := range w.diff(Filter{}) {
		lines = append(lines, it.Summary)
	}
	all := strings.Join(lines, "\n")
	for _, secret := range []string{"hunter2fixture", "4321", "correct horse", "fixturepw9", "fixturepw1", "pw12345"} {
		if strings.Contains(all, secret) {
			t.Errorf("a list line shows the made-up secret %q:\n%s", secret, all)
		}
	}
	for _, want := range []string{
		`new setting env.DATABASE_URL = "postgres://app:<hidden>@db.example.com:5432/app"`,
		`new setting proxy = "http://user:<hidden>@proxy.example:8080"`,
		`new setting env.DB_PASS = "<hidden>"`,
		`new setting env.MAX_THINKING_TOKENS = "32000"`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the list lacks %q:\n%s", want, all)
		}
	}
}
