package redirectallow

import (
	"errors"
	"strings"
	"testing"
)

func TestParsePattern_Valid(t *testing.T) {
	tests := []struct {
		entry string
		want  string
	}{
		{"https://app.example.com/auth/done", "https://app.example.com/auth/done"},
		{"  HTTPS://App.Example.COM/Auth  ", "https://app.example.com/Auth"},
		{"https://app.example.com", "https://app.example.com/"},
		{"https://app.example.com/", "https://app.example.com/"},
		{"https://app.example.com:443/x", "https://app.example.com/x"},
		{"https://app.example.com:8443/x", "https://app.example.com:8443/x"},
		{"https://app.example.com/cb/*", "https://app.example.com/cb/*"},
		{"https://app.example.com/*", "https://app.example.com/*"},
		{"https://app.example.com/trailing/", "https://app.example.com/trailing/"},
		{"http://127.0.0.1:*/cb/*", "http://127.0.0.1:*/cb/*"},
		{"http://[::1]:*/cb/*", "http://[::1]:*/cb/*"},
		{"http://localhost:5173", "http://localhost:5173/"},
		{"http://localhost:80/", "http://localhost/"},
		{"https://10.0.0.1/cb", "https://10.0.0.1/cb"},
		{"https://[2001:db8::1]:8443/cb", "https://[2001:db8::1]:8443/cb"},
		{"https://app1.example.com/cb", "https://app1.example.com/cb"},
		{"https://123abc.example/cb", "https://123abc.example/cb"},
		{"https://127.0.0.1:*/cb", "https://127.0.0.1:*/cb"},
	}
	for _, tt := range tests {
		t.Run(tt.entry, func(t *testing.T) {
			p, err := ParsePattern(tt.entry)
			if err != nil {
				t.Fatalf("ParsePattern(%q) error = %v", tt.entry, err)
			}
			if got := p.String(); got != tt.want {
				t.Fatalf("ParsePattern(%q).String() = %q, want %q", tt.entry, got, tt.want)
			}
		})
	}
}

func TestParsePattern_Invalid(t *testing.T) {
	tests := []string{
		"",
		"   ",
		"app.example.com/cb",
		"/relative/path",
		"//app.example.com/cb",
		"javascript:alert(1)",
		"data:text/html,x",
		"ftp://app.example.com/",
		"http://app.example.com/cb",       // http only for loopback
		"http://127.0.0.2/cb",             // not a loopback host we accept
		"https://*.example.com/cb",        // no host wildcards
		"https://*/cb",                    // no host wildcards
		"https://app.example.com:*/cb",    // port wildcard only for loopback
		"https://app.example.com/cb*",     // partial segment wildcard
		"https://app.example.com/*/cb",    // wildcard not in last segment
		"https://app.example.com/cb/**",   // not a whole-segment wildcard
		"https://user@app.example.com/cb", // userinfo
		"https://app.example.com@evil.example/cb",
		"https://app.example.com/cb?x=1",
		"https://app.example.com/cb#x",
		"https://app.example.com/cb?",
		"https://app.example.com/c b",
		"https://app.example.com/cb\\x",
		"https://app.example.com\\@evil.example/",
		"https://app.example.com/%2e%2e/cb",
		"https://app.example.com/a%2Fb",
		"https://app.example.com/./cb",
		"https://app.example.com/a/../cb",
		"https://app.example.com//cb",
		"https://app.example.com./cb",
		"https://app%2eexample.com/cb",
		"https://app.example.com:0/cb",
		"https://app.example.com:65536/cb",
		"https://app.example.com:08443/cb",
		"https://app.example.com:/cb",
		"https:///cb",
		"https://app.example.com/c\nb",
		// IP hosts must be canonical: browsers read these as other addresses
		"https://0x7f.1/cb",
		"https://2130706433/cb",
		"https://127.1/cb",
		"https://127.000.000.001/cb",
		"https://1.2.3.04/cb",
		"https://1.2.3/cb",
		"https://256.1.1.1/cb",
		"https://[0:0:0:0:0:0:0:1]/cb",
		"https://[::0001]/cb",
		"https://[::FFFF:127.0.0.1]/cb",
		"https://[::ffff:7f00:1]/cb",
		"https://[1::2::3]/cb",
		"https://[example.com]/cb",
		"https://app.example.com]/cb",
		"https://[app.example.com/cb",
		"http://[::1/cb",
		"https://10.0.0.1:99999/cb",
		"https://exİmple.com/cb",    // U+0130 lowercases to ASCII "i" in Go
		"https://bücher.example/cb", // IDN must be punycode
		"https://app.example.com/cb\x00",
		"https://app.example.com/" + strings.Repeat("a", MaxLength),
	}
	for _, entry := range tests {
		t.Run(entry, func(t *testing.T) {
			if p, err := ParsePattern(entry); err == nil {
				t.Fatalf("ParsePattern(%q) = %+v, want error", entry, p)
			} else if !errors.Is(err, ErrInvalidPattern) {
				t.Fatalf("ParsePattern(%q) error %v does not wrap ErrInvalidPattern", entry, err)
			}
		})
	}
}

func TestParsePatterns_NormalizesAndDedupes(t *testing.T) {
	_, normalized, err := ParsePatterns([]string{
		"https://App.Example.com/x",
		"https://app.example.com:443/x",
		"http://127.0.0.1:*/cb/*",
	})
	if err != nil {
		t.Fatalf("ParsePatterns error = %v", err)
	}
	want := []string{"https://app.example.com/x", "http://127.0.0.1:*/cb/*"}
	if strings.Join(normalized, ",") != strings.Join(want, ",") {
		t.Fatalf("normalized = %v, want %v", normalized, want)
	}
}

func TestParsePatterns_Limits(t *testing.T) {
	entries := make([]string, MaxEntries+1)
	for i := range entries {
		entries[i] = "https://app.example.com/x"
	}
	if _, _, err := ParsePatterns(entries); err == nil {
		t.Fatalf("ParsePatterns with %d entries: want error", len(entries))
	}
	if _, _, err := ParsePatterns([]string{"https://app.example.com/x", "http://evil.example/"}); err == nil {
		t.Fatalf("ParsePatterns with one invalid entry: want error")
	}
	if p, n, err := ParsePatterns(nil); err != nil || len(p) != 0 || len(n) != 0 {
		t.Fatalf("ParsePatterns(nil) = %v, %v, %v; want empty, no error", p, n, err)
	}
}

func mustPatterns(t *testing.T, entries ...string) []Pattern {
	t.Helper()
	p, _, err := ParsePatterns(entries)
	if err != nil {
		t.Fatalf("ParsePatterns(%v) error = %v", entries, err)
	}
	return p
}

func TestMatch(t *testing.T) {
	patterns := mustPatterns(t,
		"https://app.example.com/auth/done",
		"https://root.example.com",
		"http://127.0.0.1:*/cb/*",
		"http://[::1]:*/cb/*",
		"https://fixed.example.com:8443/cb",
		"https://nonce.example.com/n/*",
	)
	tests := []struct {
		redirect string
		want     bool
	}{
		// allowed
		{"https://app.example.com/auth/done", true},
		{"https://APP.example.com/auth/done", true},
		{"HTTPS://app.example.com/auth/done", true},
		{"https://app.example.com:443/auth/done", true},
		{"https://app.example.com/auth/done?next=%2Fhome", true},
		{"https://root.example.com", true},
		{"https://root.example.com/", true},
		{"https://root.example.com/?a=1", true},
		{"http://127.0.0.1:53127/cb/Zx9_aB-3", true},
		{"http://127.0.0.1/cb/abc", true},
		{"http://[::1]:4000/cb/abc", true},
		{"https://fixed.example.com:8443/cb", true},
		{"https://nonce.example.com/n/" + strings.Repeat("a", 128), true},

		// host / scheme
		{"https://evil.example/auth/done", false},
		{"https://app.example.com.evil.example/auth/done", false},
		{"https://evilapp.example.com/auth/done", false},
		{"https://app.example.com./auth/done", false},
		{"http://app.example.com/auth/done", false},
		{"https://app%2eexample.com/auth/done", false},
		{"https://app.example.com%2f@evil.example/auth/done", false},
		{"http://localhost:53127/cb/abc", false},
		{"http://127.0.0.2:53127/cb/abc", false},
		{"https://127.0.0.1:53127/cb/abc", false},
		{"//app.example.com/auth/done", false},
		{"/auth/done", false},
		{"https:/app.example.com/auth/done", false},
		{"https:app.example.com/auth/done", false},
		{"javascript:alert(1)//https://app.example.com/auth/done", false},
		{"data:text/html,<script>alert(1)</script>", false},

		// non-ASCII hosts: Go folds U+0130 to "i", browsers (UTS46) do not
		{"https://fİxed.example.com:8443/cb", false}, // folds to fixed.example.com
		{"https://FİXED.EXAMPLE.COM:8443/cb", false},
		{"https://fixed.example.com:8443/cb", true},
		{"https://ápp.example.com/auth/done", false},

		// userinfo / separators
		{"https://app.example.com@evil.example/auth/done", false},
		{"https://user:pass@app.example.com/auth/done", false},
		{"https://app.example.com\\@evil.example/auth/done", false},
		{"https://app.example.com\\.evil.example/auth/done", false},
		{"https://app.example.com/auth/done\\..\\x", false},

		// port
		{"https://app.example.com:8443/auth/done", false},
		{"https://fixed.example.com/cb", false},
		{"https://fixed.example.com:9443/cb", false},
		{"https://app.example.com:/auth/done", false},
		{"https://app.example.com:0443/auth/done", false},

		// path
		{"https://app.example.com/auth/done/", false},
		{"https://app.example.com/auth/donex", false},
		{"https://app.example.com/auth", false},
		{"https://app.example.com/auth/done/../../x", false},
		{"https://app.example.com/auth/./done", false},
		{"https://app.example.com/auth//done", false},
		{"https://app.example.com/auth%2Fdone", false},
		{"https://app.example.com/auth/%64one", false},
		{"https://root.example.com/x", false},
		{"http://127.0.0.1:5000/cb/", false},
		{"http://127.0.0.1:5000/cb", false},
		{"http://127.0.0.1:5000/cb/x/extra", false},
		{"http://127.0.0.1:5000/cb/a.b", false},
		{"http://127.0.0.1:5000/cb/a%2Fb", false},
		{"http://127.0.0.1:5000/cb/..", false},
		{"http://127.0.0.1:5000/cbx/abc", false},
		{"https://nonce.example.com/n/" + strings.Repeat("a", 129), false},

		// fragment / unsafe characters / length
		{"https://app.example.com/auth/done#x", false},
		{"https://app.example.com/auth/done#", false},
		{"https://app.example.com/auth/done\n", false},
		{"https://app.example.com/auth/done\r\nSet-Cookie: x", false},
		{"https://app.example.com/auth/done\t", false},
		{" https://app.example.com/auth/done", false},
		{"https://app.example.com/auth/done?" + strings.Repeat("a", MaxLength), false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.redirect, func(t *testing.T) {
			if got := Match(patterns, tt.redirect); got != tt.want {
				t.Fatalf("Match(%q) = %v, want %v", tt.redirect, got, tt.want)
			}
		})
	}
}

func TestMatch_EmptyAllowlistDeniesEverything(t *testing.T) {
	if Match(nil, "https://app.example.com/") {
		t.Fatalf("Match(nil, ...) = true, want false")
	}
}

func TestMatch_RootWildcard(t *testing.T) {
	patterns := mustPatterns(t, "https://app.example.com/*")
	if !Match(patterns, "https://app.example.com/abc") {
		t.Fatalf("root wildcard should match one segment")
	}
	if Match(patterns, "https://app.example.com/") || Match(patterns, "https://app.example.com/a/b") {
		t.Fatalf("root wildcard must match exactly one non-empty segment")
	}
}

func TestFromConfig(t *testing.T) {
	p, malformed := FromConfig(nil)
	if len(p) != 0 || malformed {
		t.Fatalf("FromConfig(nil) = %v, %v; want empty, false", p, malformed)
	}

	p, malformed = FromConfig([]any{"https://app.example.com/x", 42, "http://evil.example/"})
	if len(p) != 1 || !malformed {
		t.Fatalf("FromConfig(mixed) = %d patterns, malformed=%v; want 1, true", len(p), malformed)
	}
	if !Match(p, "https://app.example.com/x") {
		t.Fatalf("valid entry from config should match")
	}

	p, malformed = FromConfig("https://app.example.com/x")
	if len(p) != 0 || !malformed {
		t.Fatalf("FromConfig(string) = %v, %v; want empty, true", p, malformed)
	}

	p, malformed = FromConfig([]string{"https://app.example.com/x"})
	if len(p) != 1 || malformed {
		t.Fatalf("FromConfig([]string) = %v, %v; want 1, false", p, malformed)
	}
}

func TestRedactedTarget(t *testing.T) {
	if got := RedactedTarget("https://Evil.Example:8443/secret/nonce?x=1"); got != "https://evil.example:8443" {
		t.Fatalf("RedactedTarget = %q", got)
	}
	if got := RedactedTarget("http://127.0.0.İ:5000/cb/x"); got != "http://127.0.0.İ:5000" {
		t.Fatalf("RedactedTarget(non-ASCII) = %q, must not fold to an ASCII lookalike", got)
	}
	if got := RedactedTarget("not a url"); got != "<unparseable>" {
		t.Fatalf("RedactedTarget(garbage) = %q", got)
	}
}

func TestCheckPath(t *testing.T) {
	ok := map[string]string{"": "/", "/": "/", "/a": "/a", "/a/b/": "/a/b/", "/a-b_c.d": "/a-b_c.d"}
	for in, want := range ok {
		got, err := checkPath(in)
		if err != nil || got != want {
			t.Fatalf("checkPath(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}
	for _, in := range []string{"a", "/%2e", "/a%2Fb", "/.", "/..", "/a/./b", "/a/../b", "//", "/a//b", "/%"} {
		if got, err := checkPath(in); err == nil {
			t.Fatalf("checkPath(%q) = %q, want error", in, got)
		}
	}
}
