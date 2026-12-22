package github

import (
	"regexp"
	"strings"
)

// GitHub masks secrets it knows about as ***, but not values derived from
// them, secrets printed by tools, or credentials in URLs. These patterns are
// a second line of defence before log text reaches the model. Redaction is
// best-effort: a pattern list can never be complete.
var redactions = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)`), "[REDACTED PRIVATE KEY]"},
	{regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), "[REDACTED GITHUB TOKEN]"},
	{regexp.MustCompile(`\b(AKIA|ASIA)[A-Z0-9]{16}\b`), "[REDACTED AWS KEY ID]"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "[REDACTED SLACK TOKEN]"},
	{regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`), "[REDACTED ANTHROPIC KEY]"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`), "[REDACTED JWT]"},
	{regexp.MustCompile(`(?i)(authorization:\s*(bearer|basic|token)\s+)\S+`), "${1}[REDACTED]"},
	{regexp.MustCompile(`(://[^/\s:@]+:)[^@\s/]+@`), "${1}[REDACTED]@"},
	{regexp.MustCompile(`(?i)\b([A-Z0-9_]*(password|passwd|secret|token|api_?key|access_?key)[A-Z0-9_]*\s*[=:]\s*)("[^"]*"|'[^']*'|\S+)`), "${1}[REDACTED]"},
}

// Redact replaces likely credentials in s.
func Redact(s string) string {
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return s
}

var (
	ansi      = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	timestamp = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z `)
)

// cleanLine removes the per-line timestamp GitHub adds and terminal colour
// codes, which cost tokens and carry no information for the model.
func cleanLine(s string) string {
	s = strings.TrimRight(s, "\r")
	s = timestamp.ReplaceAllString(s, "")
	return ansi.ReplaceAllString(s, "")
}
