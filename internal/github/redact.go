package github

import (
	"regexp"
	"strings"
)

// Errors built from an unexpected GitHub response carry a short piece of the
// body to help debugging, and they end up in logs. A body can echo credentials
// (an installation token, a JWT, a private key, an Authorization header), so
// the piece is redacted first and cut afterwards: cutting first could leave
// the head of a token that the patterns no longer recognize.
var secretPatterns = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), "[redacted]"},
	// A JSON value under a key that names a secret.
	{regexp.MustCompile(`(?i)("(?:[a-z_]*token|authorization|password|secret|[a-z_]*private_key|client_secret|key)"\s*:\s*)"[^"]*"`), `${1}"[redacted]"`},
	// GitHub token formats.
	{regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_)[A-Za-z0-9_]{8,}`), "[redacted]"},
	// A JWT (the App JWT is sent as a bearer token).
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.?[A-Za-z0-9_-]*`), "[redacted]"},
	// "Bearer x" or "token x" as an Authorization header value would read.
	{regexp.MustCompile(`(?i)\b(?:bearer|token)\s+[A-Za-z0-9._~+/=-]{8,}`), "[redacted]"},
	// Any other long opaque run: not words, not something worth logging.
	{regexp.MustCompile(`[A-Za-z0-9_+/=-]{40,}`), "[redacted]"},
}

// redactBody returns body as a single line without anything that looks like a
// credential, at most max bytes long ("..." marks a cut).
func redactBody(body []byte, max int) string {
	s := string(body)
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.with)
	}
	s = strings.Join(strings.Fields(s), " ")
	if max > 0 && len(s) > max {
		s = strings.ToValidUTF8(s[:max], "") + "..."
	}
	return s
}
