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

func TestDoubleRedactionPreservesPlaceholder(t *testing.T) {
	sentinel := errors.New("auth failed")

	t.Run("calling redact.Error twice with ACT password is idempotent", func(t *testing.T) {
		orig := fmt.Errorf("relay password ACT rejected: %w", sentinel)
		first := Error(orig, "ACT")
		second := Error(first, "ACT")
		want := "relay password [REDACTED] rejected: auth failed"
		if first.Error() != want {
			t.Fatalf("first redaction = %q, want %q", first.Error(), want)
		}
		if second.Error() != want {
			t.Fatalf("second redaction = %q, want %q", second.Error(), want)
		}
		if !errors.Is(second, sentinel) {
			t.Fatal("second redaction lost wrapped error identity")
		}
	})

	t.Run("re-redacting wrapped error preserves placeholder and redacts remaining secrets", func(t *testing.T) {
		orig := fmt.Errorf("room secret-room password ACT: %w", sentinel)
		first := Error(orig, "secret-room")
		wrapped := fmt.Errorf("dial relay: %w", first)
		second := Error(wrapped, "ACT")
		want := "dial relay: room [REDACTED] password [REDACTED]: auth failed"
		if second.Error() != want {
			t.Fatalf("second redaction = %q, want %q", second.Error(), want)
		}
		if !errors.Is(second, sentinel) {
			t.Fatal("wrapped second redaction lost wrapped error identity")
		}
	})

	t.Run("secret extending beyond placeholder is still redacted", func(t *testing.T) {
		got := String("foo[REDACTED]bar", "foo[REDACTED]bar")
		if got != "[REDACTED]" {
			t.Fatalf("got %q, want %q", got, "[REDACTED]")
		}
	})

	t.Run("secret crossing placeholder edge stays idempotent", func(t *testing.T) {
		tests := []struct {
			name   string
			input  string
			secret string
			want   string
		}{
			{
				name:   "leading edge overlap",
				input:  "foofoo[",
				secret: "foo[",
				want:   "foo[REDACTED]",
			},
			{
				name:   "trailing edge overlap",
				input:  "]barbar",
				secret: "]bar",
				want:   "[REDACTED]bar",
			},
			{
				name:   "repeated prefix before bracket does not erode across passes",
				input:  "aaaa[",
				secret: "a[",
				want:   "aaa[REDACTED]",
			},
			{
				name:   "multi-char leading edge overlap",
				input:  "foofoo[RED",
				secret: "foo[RED",
				want:   "foo[REDACTED]",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				first := String(tt.input, tt.secret)
				if first != tt.want {
					t.Fatalf("first pass = %q, want %q", first, tt.want)
				}
				second := String(first, tt.secret)
				if second != tt.want {
					t.Fatalf("second pass = %q, want %q", second, tt.want)
				}
				third := String(second, tt.secret)
				if third != tt.want {
					t.Fatalf("third pass = %q, want %q", third, tt.want)
				}
			})
		}
	})

	t.Run("adjacent disjoint secret next to placeholder is still redacted", func(t *testing.T) {
		got := String("foo[REDACTED]bar", "foo", "bar")
		if got != "[REDACTED][REDACTED][REDACTED]" {
			t.Fatalf("got %q, want %q", got, "[REDACTED][REDACTED][REDACTED]")
		}
	})

	t.Run("enclosing secret crossing a second placeholder edge does not corrupt it", func(t *testing.T) {
		input := "foo[REDACTED]bar[REDACTED]"
		got := String(input, "foo[REDACTED]bar[")
		if got != input {
			t.Fatalf("got %q, want %q", got, input)
		}
	})
}
