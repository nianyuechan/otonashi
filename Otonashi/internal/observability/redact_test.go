package observability

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeAttrMasksCredentialKeys(t *testing.T) {
	keys := []string{
		"token", "Token", "access_token", "onebot.access_token", "render_auth_token",
		"secret", "client_secret", "password", "passwd", "authorization",
		"Authorization", "cookie", "set-cookie", "login_code", "credential",
		"api_key", "apikey", "access_key",
	}
	for _, key := range keys {
		if got := SanitizeAttr(key, "s3cr3t-value"); got != maskedSecret {
			t.Fatalf("SanitizeAttr(%q) = %q, want %q", key, got, maskedSecret)
		}
	}
	if got := SanitizeAttr("token", ""); got != "" {
		t.Fatalf("empty credential value = %q, want empty", got)
	}
}

func TestSanitizeAttrKeepsBusinessKeys(t *testing.T) {
	// The memes template name and the login method enum look sensitive but are
	// ordinary business values; masking them would destroy the diagnostic value
	// of the log view without removing any secret.
	cases := map[string]string{
		"key":     "capoo_love",
		"method":  "token",
		"link":    "heybox-link-id",
		"post_id": "1234567890",
		"song":    "1974434677",
		"emoji":   "doge",
	}
	for key, want := range cases {
		if got := SanitizeAttr(key, want); got != want {
			t.Fatalf("SanitizeAttr(%q, %q) = %q, want unchanged", key, want, got)
		}
	}
}

func TestSanitizeAttrMasksNumericAccounts(t *testing.T) {
	cases := map[string]string{
		"account":    "20******77",
		"account_id": "20******77",
		"self_id":    "20******77",
		"user_id":    "20******77",
		"group_id":   "20******77",
		"qq":         "20******77",
		"expected":   "20******77",
		"got":        "20******77",
	}
	for key, want := range cases {
		if got := SanitizeAttr(key, "2012345677"); got != want {
			t.Fatalf("SanitizeAttr(%q) = %q, want %q", key, got, want)
		}
	}
	if got := SanitizeAttr("account", "default"); got != "default" {
		t.Fatalf("non-numeric account = %q, want unchanged", got)
	}
	if got := SanitizeAttr("qq", "1234"); got != maskedSecret {
		t.Fatalf("short account = %q, want %q", got, maskedSecret)
	}
}

func TestSanitizeAttrStripsURLUserinfoAndQuery(t *testing.T) {
	got := SanitizeAttr("url", "https://user:pass@example.com/v1/render?token=abc&code=xyz#frag")
	if got != "https://***@example.com/v1/render" {
		t.Fatalf("url = %q", got)
	}
	if got := SanitizeAttr("endpoint", "http://127.0.0.1:6060/api/logs"); got != "http://127.0.0.1:6060/api/logs" {
		t.Fatalf("loopback endpoint = %q", got)
	}
	if got := SanitizeAttr("proxy", "http://127.0.0.1:7897"); got != "http://127.0.0.1:7897" {
		t.Fatalf("proxy = %q", got)
	}
}

func TestSanitizeMessageMasksTextPatterns(t *testing.T) {
	cases := map[string]string{
		"probe https://example.com/a?code=abc failed":      "probe https://example.com/a failed",
		"ws connect ws://user:pw@127.0.0.1:6700/x?token=1": "ws connect ws://***@127.0.0.1:6700/x",
		"Authorization: Bearer abc.def-ghi":                "Authorization: Bearer ***",
		"retry with token=abcdef":                          "retry with token=***",
		"login code=123456 rejected":                       "login code=*** rejected",
		"plain message without secrets":                    "plain message without secrets",
	}
	for input, want := range cases {
		if got := SanitizeMessage(input); got != want {
			t.Fatalf("SanitizeMessage(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSanitizeStripsLocalPaths(t *testing.T) {
	if got := SanitizeMessage(`opened D:\Users\example\data\plugin-state.sqlite`); got != "opened "+pathPrefix+"plugin-state.sqlite" {
		t.Fatalf("windows path = %q", got)
	}
	if got := SanitizeMessage("crashed in /home/operator/bot/official_server.py"); got != "crashed in "+pathPrefix+"official_server.py" {
		t.Fatalf("unix path = %q", got)
	}
	if got := SanitizeAttr("path", "data/plugin-state.sqlite"); got != pathPrefix+"plugin-state.sqlite" {
		t.Fatalf("relative path key = %q", got)
	}
	if got := SanitizeAttr("workdir", `D:\bot\work`); got != pathPrefix+"work" {
		t.Fatalf("workdir = %q", got)
	}
	if got := SanitizeAttr("script", "official_server.py"); got != "official_server.py" {
		t.Fatalf("bare script name = %q", got)
	}
	if got := SanitizeAttr("python", "/usr/bin/python3"); got != pathPrefix+"python3" {
		t.Fatalf("python = %q", got)
	}
	if got := SanitizeAttr("config", "plugins.settings"); got != "plugins.settings" {
		t.Fatalf("non-path config value = %q", got)
	}
	// A sanitized URL must never be rewritten by the path rules.
	if got := SanitizeMessage("GET http://127.0.0.1:6060/api/logs -> 200"); got != "GET http://127.0.0.1:6060/api/logs -> 200" {
		t.Fatalf("url mangled by path rules: %q", got)
	}
}

func TestSanitizeTruncatesLongText(t *testing.T) {
	long := strings.Repeat("x", MaxLogTextRunes+120)
	got := SanitizeMessage(long)
	if utf8.RuneCountInString(got) != MaxLogTextRunes+1 {
		t.Fatalf("truncated length = %d runes", utf8.RuneCountInString(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated value must end with an ellipsis: %q", got[len(got)-8:])
	}
	if got := SanitizeAttr("output", long); utf8.RuneCountInString(got) != MaxLogTextRunes+1 {
		t.Fatalf("attr truncated length = %d runes", utf8.RuneCountInString(got))
	}
}

func TestMaskAccountText(t *testing.T) {
	cases := map[string]string{
		"2012345677": "20******77",
		"12345":      "12*45",
		"1234":       maskedSecret,
		"12":         maskedSecret,
	}
	for input, want := range cases {
		if got := MaskAccountText(input); got != want {
			t.Fatalf("MaskAccountText(%q) = %q, want %q", input, got, want)
		}
	}
	if got := MaskAccountID(2012345677); got != "20******77" {
		t.Fatalf("MaskAccountID = %q", got)
	}
}
