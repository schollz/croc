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
		{
			name:    "literal secret containing placeholder text is redacted",
			input:   "foo[REDACTED]bar[REDACTED]",
			secrets: []string{"foo[REDACTED]bar["},
			want:    "[REDACTED]REDACTED]",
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
		outer := fmt.Errorf("send: %w", second)
		third := Error(outer, "ACT")
		if wantOuter := "send: " + want; third.Error() != wantOuter {
			t.Fatalf("third redaction = %q, want %q", third.Error(), wantOuter)
		}
		if !errors.Is(third, sentinel) {
			t.Fatal("wrapped redaction lost wrapped error identity")
		}
	})

	t.Run("re-redacting direct error merges overlapping secrets from separate calls", func(t *testing.T) {
		orig := fmt.Errorf("token xsecret123: %w", sentinel)
		first := Error(orig, "xse")
		second := Error(first, "secret123")
		want := "token [REDACTED]: auth failed"
		if second.Error() != want {
			t.Fatalf("second redaction = %q, want %q", second.Error(), want)
		}
		if !errors.Is(second, sentinel) {
			t.Fatal("second redaction lost wrapped error identity")
		}
	})

	t.Run("re-redacting direct and wrapped errors with edge-crossing secrets stays idempotent", func(t *testing.T) {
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
				orig := fmt.Errorf("%s: %w", tt.input, sentinel)
				wantDirect := tt.want + ": auth failed"

				first := Error(orig, tt.secret)
				second := Error(first, tt.secret)
				if first.Error() != wantDirect || second.Error() != wantDirect {
					t.Fatalf("direct passes = (%q, %q), want %q", first.Error(), second.Error(), wantDirect)
				}

				wrapped := fmt.Errorf("dial: %w", first)
				wantWrapped := "dial: " + wantDirect
				wrappedSecond := Error(wrapped, tt.secret)
				wrappedThird := Error(wrappedSecond, tt.secret)
				if wrappedSecond.Error() != wantWrapped || wrappedThird.Error() != wantWrapped {
					t.Fatalf("wrapped passes = (%q, %q), want %q", wrappedSecond.Error(), wrappedThird.Error(), wantWrapped)
				}
				if !errors.Is(wrappedThird, sentinel) {
					t.Fatal("wrapped redaction lost sentinel identity")
				}
			})
		}
	})

	t.Run("literal password containing [REDACTED] is distinguished from earlier placeholder", func(t *testing.T) {
		secret := "foo[REDACTED]bar["
		orig := fmt.Errorf("pw %s token secret-token: %w", secret, sentinel)

		// Pass 1 redacts only secret-token; the literal "[REDACTED]" inside secret
		// was not emitted by redact.Error, so pass 2 still redacts the whole secret.
		first := Error(orig, "secret-token")
		wrapped := fmt.Errorf("dial: %w", first)
		second := Error(wrapped, secret)
		want := "dial: pw [REDACTED] token [REDACTED]: auth failed"
		if second.Error() != want {
			t.Fatalf("got %q, want %q", second.Error(), want)
		}
		if strings.Contains(second.Error(), secret) {
			t.Fatalf("secret leaked in output: %q", second.Error())
		}
		if !errors.Is(second, sentinel) {
			t.Fatal("wrapped redaction lost sentinel identity")
		}
	})

	t.Run("raw password containing [REDACTED] followed by literal [REDACTED] is never left unredacted", func(t *testing.T) {
		secret := "foo[REDACTED]bar["
		orig := fmt.Errorf("%sREDACTED]: %w", secret, sentinel)
		first := Error(orig, secret)
		second := Error(first, secret)
		want := "[REDACTED]REDACTED]: auth failed"
		if first.Error() != want || second.Error() != want {
			t.Fatalf("passes = (%q, %q), want %q", first.Error(), second.Error(), want)
		}
		if strings.Contains(second.Error(), secret) {
			t.Fatalf("secret leaked in output: %q", second.Error())
		}
	})
}
