// Package redirectallow parses and matches the per-app allowlist of
// destinations that GET /{app}/auth/google/login may send the app JWT to.
//
// Entries are URL patterns, not regular expressions. Only two wildcards
// exist: a port of "*" (loopback hosts only, for RFC 8252 native clients
// that listen on a random port) and a final path segment of "*" (exactly
// one segment of [A-Za-z0-9_-]{1,128}, for a per-login nonce). Everything
// else is compared exactly on the parsed URL, never by string prefix or
// suffix, because prefix/suffix and regex matching are the classic ways an
// open-redirect allowlist gets bypassed.
//
// The package has no dependencies outside the standard library so that
// both internal/auth (runtime check) and internal/dashboard (save-time
// validation) can import it.
package redirectallow

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	// MaxEntries is the maximum number of allowlist entries per app.
	MaxEntries = 20
	// MaxLength is the maximum length of an entry and of a redirect URL.
	MaxLength = 2048
)

// ErrInvalidPattern is wrapped by every error ParsePattern returns.
var ErrInvalidPattern = errors.New("invalid redirect_allowlist entry")

var segmentRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// loopbackHosts are the hosts that may use plain http and a "*" port.
// Stored without IPv6 brackets, the same form url.URL.Hostname returns.
var loopbackHosts = map[string]bool{
	"127.0.0.1": true,
	"::1":       true,
	"localhost": true,
}

// Pattern is one parsed allowlist entry.
type Pattern struct {
	Scheme string // "https", or "http" on a loopback host
	Host   string // lowercased, no IPv6 brackets
	// Port is "" for the scheme's default port, "*" for any port
	// (loopback only), or a decimal port number.
	Port string
	// Path is the exact path to match, or the prefix before the wildcard
	// segment when WildcardLastSegment is set. Never empty: "" becomes "/".
	Path                string
	WildcardLastSegment bool
}

// String renders the pattern in its normalized entry form.
func (p Pattern) String() string {
	host := p.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if p.Port != "" {
		host += ":" + p.Port
	}
	path := p.Path
	if p.WildcardLastSegment {
		if !strings.HasSuffix(path, "/") {
			path += "/"
		}
		path += "*"
	}
	return p.Scheme + "://" + host + path
}

func invalid(entry, reason string) error {
	return fmt.Errorf("%w %q: %s", ErrInvalidPattern, entry, reason)
}

// isASCII reports whether s has only ASCII bytes. Hosts must be ASCII:
// Go's strings.ToLower folds some non-ASCII letters to ASCII ("İ" U+0130
// becomes "i"), while browsers map the same host through UTS46 to a
// different (punycode) domain. Comparing a lowercased non-ASCII host
// would therefore accept a URL that the browser resolves elsewhere.
// Internationalized hosts must be written in punycode (xn--...).
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// isNumericLabel reports whether a host label is all decimal digits or a
// 0x-prefixed hex number. The WHATWG URL parser treats a host whose last
// label is numeric as an IPv4 address, in any of its legacy forms.
func isNumericLabel(label string) bool {
	if label == "" {
		return false
	}
	digits := true
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			digits = false
			break
		}
	}
	if digits {
		return true
	}
	if len(label) > 2 && (label[:2] == "0x" || label[:2] == "0X") {
		for i := 2; i < len(label); i++ {
			c := label[i]
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
		return true
	}
	return false
}

// checkCanonicalHost rejects hosts that Go and browsers read differently,
// so a saved entry always shows the host a browser really reaches: IP
// addresses must be written in canonical form (dotted-quad IPv4 without
// leading zeros; IPv6 in its shortest form, in brackets), and square
// brackets may only wrap an IPv6 address. Browsers would otherwise send
// "https://127.1", "https://2130706433" or "https://0x7f.1" to 127.0.0.1.
func checkCanonicalHost(host, authority string) error {
	bracketed := strings.HasPrefix(authority, "[")
	if strings.ContainsAny(host, "[]") || (!bracketed && strings.ContainsAny(authority, "[]")) {
		return errors.New("square brackets are only allowed around an IPv6 address")
	}
	if bracketed || strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() || addr.Is4In6() || addr.String() != host {
			return errors.New("IPv6 hosts must be written in canonical form, e.g. [::1]")
		}
		return nil
	}
	labels := strings.Split(host, ".")
	if isNumericLabel(labels[len(labels)-1]) {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is4() || addr.String() != host {
			return errors.New("IPv4 hosts must be written as four decimal numbers without leading zeros, e.g. 127.0.0.1")
		}
	}
	return nil
}

// hasUnsafeChars reports control characters, whitespace or a backslash.
func hasUnsafeChars(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || r == '\\' {
			return true
		}
		if r >= 0x80 && (r <= 0x9f || r == 0xa0 || r == 0x2028 || r == 0x2029 || r == 0xfeff) {
			return true
		}
	}
	return false
}

// checkPath validates an escaped path and returns it with "" normalized
// to "/". It rejects percent-escapes, dot segments and empty inner segments.
func checkPath(escaped string) (string, error) {
	if strings.Contains(escaped, "%") {
		return "", errors.New("percent-encoded characters are not allowed in the path")
	}
	if escaped == "" || escaped == "/" {
		return "/", nil
	}
	if !strings.HasPrefix(escaped, "/") {
		return "", errors.New("path must start with /")
	}
	segs := strings.Split(escaped[1:], "/")
	for i, s := range segs {
		if s == "." || s == ".." {
			return "", errors.New("dot segments are not allowed in the path")
		}
		// An empty final segment is a trailing slash, which is allowed.
		if s == "" && i != len(segs)-1 {
			return "", errors.New("empty path segments are not allowed")
		}
	}
	return escaped, nil
}

// ParsePattern validates one allowlist entry and returns its parsed form.
// Errors are in English, wrap ErrInvalidPattern, and are safe to return to
// the caller (they only echo the entry back).
func ParsePattern(entry string) (Pattern, error) {
	raw := strings.TrimSpace(entry)
	if raw == "" {
		return Pattern{}, invalid(entry, "entry is empty")
	}
	if len(raw) > MaxLength {
		return Pattern{}, invalid(raw[:64]+"...", fmt.Sprintf("entry is longer than %d characters", MaxLength))
	}
	if hasUnsafeChars(raw) {
		return Pattern{}, invalid(raw, "whitespace, control characters and backslashes are not allowed")
	}
	if strings.ContainsAny(raw, "?#") {
		return Pattern{}, invalid(raw, "query strings and fragments are not allowed")
	}

	schemeEnd := strings.Index(raw, "://")
	if schemeEnd <= 0 {
		return Pattern{}, invalid(raw, "entry must be an absolute URL (scheme://host/path)")
	}
	rest := raw[schemeEnd+3:]
	authority, pathPart := rest, ""
	if i := strings.Index(rest, "/"); i >= 0 {
		authority, pathPart = rest[:i], rest[i:]
	}

	// Pull out the port wildcard before url.Parse, which rejects "*".
	anyPort := false
	if strings.HasSuffix(authority, ":*") {
		anyPort = true
		authority = strings.TrimSuffix(authority, ":*")
	}
	if strings.Contains(authority, "*") {
		return Pattern{}, invalid(raw, `"*" is only allowed as the port or as the whole last path segment`)
	}
	if strings.Contains(authority, "%") {
		return Pattern{}, invalid(raw, "percent-encoded characters are not allowed in the host")
	}

	wildcard := false
	if pathPart == "/*" || strings.HasSuffix(pathPart, "/*") {
		wildcard = true
		pathPart = strings.TrimSuffix(pathPart, "*")
	}
	if strings.Contains(pathPart, "*") {
		return Pattern{}, invalid(raw, `"*" is only allowed as the port or as the whole last path segment`)
	}

	u, err := url.Parse(raw[:schemeEnd+3] + authority + pathPart)
	if err != nil {
		return Pattern{}, invalid(raw, "entry is not a valid URL")
	}
	if !u.IsAbs() || u.Opaque != "" {
		return Pattern{}, invalid(raw, "entry must be an absolute URL (scheme://host/path)")
	}
	if u.User != nil {
		return Pattern{}, invalid(raw, "user info (user@host) is not allowed")
	}

	scheme := strings.ToLower(u.Scheme)
	if !isASCII(authority) {
		return Pattern{}, invalid(raw, "host must be ASCII; write internationalized domains in punycode (xn--...)")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return Pattern{}, invalid(raw, "host is required")
	}
	if strings.HasSuffix(host, ".") {
		return Pattern{}, invalid(raw, "host must not end with a dot")
	}
	if err := checkCanonicalHost(host, authority); err != nil {
		return Pattern{}, invalid(raw, err.Error())
	}
	loopback := loopbackHosts[host]
	switch scheme {
	case "https":
	case "http":
		if !loopback {
			return Pattern{}, invalid(raw, "http is only allowed for 127.0.0.1, [::1] and localhost; use https")
		}
	default:
		return Pattern{}, invalid(raw, "scheme must be https (or http for loopback hosts)")
	}

	port := u.Port()
	if anyPort {
		if port != "" {
			return Pattern{}, invalid(raw, "invalid port")
		}
		if !loopback {
			return Pattern{}, invalid(raw, `port "*" is only allowed for 127.0.0.1, [::1] and localhost`)
		}
		port = "*"
	} else if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return Pattern{}, invalid(raw, "port must be a number between 1 and 65535")
		}
		if port == defaultPort(scheme) {
			port = "" // an explicit default port means the same as none
		}
	} else if strings.HasSuffix(authority, ":") {
		return Pattern{}, invalid(raw, "invalid port")
	}

	path, err := checkPath(u.EscapedPath())
	if err != nil {
		return Pattern{}, invalid(raw, err.Error())
	}
	// url.Parse decodes escapes into Path; an EscapedPath that differs from
	// what we fed in means the input carried escapes we already rejected,
	// or characters Go re-escaped. Either way, refuse it.
	if pathPart != "" && u.EscapedPath() != pathPart {
		return Pattern{}, invalid(raw, "path contains characters that must be percent-encoded")
	}

	return Pattern{
		Scheme:              scheme,
		Host:                host,
		Port:                port,
		Path:                path,
		WildcardLastSegment: wildcard,
	}, nil
}

// ParsePatterns validates a whole allowlist. It returns the parsed patterns
// and the normalized entries to store (trimmed, scheme and host lowercased,
// duplicates removed, input order kept).
func ParsePatterns(entries []string) ([]Pattern, []string, error) {
	if len(entries) > MaxEntries {
		return nil, nil, fmt.Errorf("%w: at most %d entries are allowed", ErrInvalidPattern, MaxEntries)
	}
	patterns := make([]Pattern, 0, len(entries))
	normalized := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		p, err := ParsePattern(e)
		if err != nil {
			return nil, nil, err
		}
		s := p.String()
		if seen[s] {
			continue
		}
		seen[s] = true
		patterns = append(patterns, p)
		normalized = append(normalized, s)
	}
	return patterns, normalized, nil
}

// FromConfig reads a stored allowlist (the []any decoded from the
// auth_providers JSONB). Entries that are not strings or do not parse are
// dropped, so a malformed stored value can only make the list stricter.
// The second result reports whether anything was dropped.
func FromConfig(raw any) (patterns []Pattern, malformed bool) {
	if raw == nil {
		return nil, false
	}
	var items []any
	switch v := raw.(type) {
	case []any:
		items = v
	case []string:
		items = make([]any, len(v))
		for i, s := range v {
			items[i] = s
		}
	default:
		return nil, true
	}
	for _, it := range items {
		s, ok := it.(string)
		if !ok {
			malformed = true
			continue
		}
		p, err := ParsePattern(s)
		if err != nil {
			malformed = true
			continue
		}
		patterns = append(patterns, p)
	}
	return patterns, malformed
}

func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

// Match reports whether redirect is an allowed destination. Any parse
// problem returns false.
func Match(patterns []Pattern, redirect string) bool {
	if len(patterns) == 0 || redirect == "" || len(redirect) > MaxLength {
		return false
	}
	if hasUnsafeChars(redirect) || strings.Contains(redirect, "#") {
		return false
	}
	u, err := url.Parse(redirect)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return false
	}
	// "https:" followed by anything but "//" (e.g. "https:/evil") parses
	// with a host-less path; insist on an authority.
	if !strings.HasPrefix(strings.ToLower(redirect), strings.ToLower(u.Scheme)+"://") {
		return false
	}
	// url.Parse decodes percent-escapes in the host (u.Host is already
	// unescaped), so check the raw authority: an escaped host is never a
	// legitimate redirect target.
	authority := redirect[len(u.Scheme)+3:]
	if i := strings.IndexAny(authority, "/?"); i >= 0 {
		authority = authority[:i]
	}
	if strings.Contains(authority, "%") || !isASCII(authority) {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.HasSuffix(host, ".") {
		return false
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return false
	}
	path, err := checkPath(u.EscapedPath())
	if err != nil {
		return false
	}

	for _, p := range patterns {
		if p.Scheme != scheme || p.Host != host {
			continue
		}
		switch p.Port {
		case "*":
		case "":
			if port != "" && port != defaultPort(scheme) {
				continue
			}
		default:
			if port != p.Port {
				continue
			}
		}
		if matchPath(p, path) {
			return true
		}
	}
	return false
}

func matchPath(p Pattern, path string) bool {
	if !p.WildcardLastSegment {
		return path == p.Path
	}
	prefix := p.Path
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	return segmentRe.MatchString(path[len(prefix):])
}

// RedactedTarget returns "scheme://host" of a URL for logging, or a fixed
// placeholder when it does not parse. Paths can carry client nonces, so
// they are never logged.
func RedactedTarget(redirect string) string {
	u, err := url.Parse(redirect)
	if err != nil || u.Scheme == "" {
		return "<unparseable>"
	}
	// Lowercase ASCII only: strings.ToLower would fold a non-ASCII "İ" to
	// "i" and log a lookalike of an allowed host instead of what was sent.
	return asciiLower(u.Scheme) + "://" + asciiLower(u.Host)
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
