package github

import (
	"strings"
	"testing"
)

// All values below are fake and shaped to match the patterns.
//
//nolint:gosec // test fixtures, not real credentials
func TestRedact(t *testing.T) {
	cases := []struct {
		name, in, leak string
	}{
		{"github pat", "pushing with ghp_aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789", "ghp_aBcD"},
		{"fine-grained pat", "token github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz", "github_pat_11"},
		{"aws key id", "AWS_ACCESS_KEY_ID AKIAIOSFODNN7EXAMPLE used", "AKIAIOSFODNN7EXAMPLE"},
		{"bearer header", "curl -H 'Authorization: Bearer abc.def-ghi'", "abc.def-ghi"},
		{"url credentials", "git clone https://bot:s3cr3tpass@github.com/x/y", "s3cr3tpass"},
		{"env assignment", "DB_PASSWORD=hunter2 ./run", "hunter2"},
		{"quoted yaml", `api_key: "q1w2e3r4"`, "q1w2e3r4"},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "eyJhbGci"},
		{"private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----", "MIIEowIBAAKCAQEA"},
		{"anthropic key", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "sk-ant-api03"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := Redact(c.in)
			if strings.Contains(out, c.leak) {
				t.Errorf("Redact(%q) = %q, still contains %q", c.in, out, c.leak)
			}
			if !strings.Contains(out, "[REDACTED") {
				t.Errorf("Redact(%q) = %q, no redaction marker", c.in, out)
			}
		})
	}
}

func TestRedactLeavesNormalLogsAlone(t *testing.T) {
	for _, s := range []string{
		"--- FAIL: TestClassify/crashloop (0.00s)",
		"pods_test.go:42: Classify() = (\"\", false), want (\"CrashLoopBackOff\", true)",
		"##[error]Process completed with exit code 1.",
		"token count: 1200", // "token" followed by a space and colon-less text
	} {
		if got := Redact(s); got != s {
			t.Errorf("Redact changed a harmless line:\n in: %q\nout: %q", s, got)
		}
	}
}

func TestCleanLine(t *testing.T) {
	in := "2026-12-22T15:04:05.1234567Z \x1b[31mFAIL\x1b[0m\r"
	if got := cleanLine(in); got != "FAIL" {
		t.Errorf("cleanLine = %q", got)
	}
}
