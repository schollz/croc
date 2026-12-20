package redact

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestErrorRedactsSecretsAndPreservesIdentity(t *testing.T) {
	sentinel := errors.New("sentinel")
	secret := "film-alibi-jet"
	err := fmt.Errorf("connection for %s failed: %w", secret, sentinel)
	got := Error(err, secret, "alibi-jet", "")
	if strings.Contains(got.Error(), secret) || strings.Contains(got.Error(), "alibi-jet") {
		t.Fatalf("secret remained in error: %q", got)
	}
	if !errors.Is(got, sentinel) {
		t.Fatal("redaction lost wrapped error identity")
	}
}

func TestStringRedactsRepeatedAndOverlappingSecrets(t *testing.T) {
	got := String("long-secret then secret then long-secret", "secret", "long-secret")
	if got != "[REDACTED] then [REDACTED] then [REDACTED]" {
		t.Fatalf("redacted string = %q", got)
	}
}

func TestStringDoesNotRescanReplacementPlaceholder(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		secrets []string
		want    string
	}{
		{
			name:    "shorter secret matches REDACT substring",
			input:   "token session-token-12345 failed with REDACT",
			secrets: []string{"session-token-12345", "REDACT"},
			want:    "token [REDACTED] failed with [REDACTED]",
		},
		{
			name:    "shorter secret matches ACT substring",
			input:   "session-token-12345",
			secrets: []string{"session-token-12345", "ACT"},
			want:    "[REDACTED]",
		},
		{
			name:    "no non-empty secrets leaves input untouched",
			input:   "plain text",
			secrets: []string{"", ""},
			want:    "plain text",
		},
		{
			name:    "shorter secret starting one char before longer secret",
			input:   "xsecret123",
			secrets: []string{"xse", "secret123"},
			want:    "[REDACTED]",
		},
		{
			name:    "partially overlapping secrets merge into one redacted span",
			input:   "prefix_ab_suffix",
			secrets: []string{"prefix_ab", "ab_suffix"},
			want:    "[REDACTED]",
		},
		{
			name:    "adjacent non-overlapping secrets stay separate",
			input:   "foobar",
			secrets: []string{"foo", "bar"},
			want:    "[REDACTED][REDACTED]",
		},
		{
			name:    "self-overlapping occurrences redact completely",
			input:   "ababa",
			secrets: []string{"aba"},
			want:    "[REDACTED]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := String(tt.input, tt.secrets...); got != tt.want {
				t.Fatalf("String(%q, %q) = %q, want %q", tt.input, tt.secrets, got, tt.want)
			}
		})
	}
}
