package cli

import (
	"flag"
	"io"
	"testing"
)

func TestParseArgs(t *testing.T) {
	newSet := func() *flag.FlagSet {
		set := flag.NewFlagSet("test", flag.ContinueOnError)
		set.SetOutput(io.Discard)
		set.Bool("a", false, "")
		set.Bool("b", false, "")
		return set
	}

	t.Run("parses defined flags", func(t *testing.T) {
		set := newSet()
		if err := parseArgs(set, []string{"-a", "-b", "pos"}, false); err != nil {
			t.Fatalf("parseArgs returned unexpected error: %v", err)
		}
		if got := set.Args(); len(got) != 1 || got[0] != "pos" {
			t.Fatalf("remaining args = %v, want [pos]", got)
		}
	})

	t.Run("rejects undefined flags normally", func(t *testing.T) {
		set := newSet()
		if err := parseArgs(set, []string{"-ab"}, false); err == nil {
			t.Fatal("expected error for undefined flag -ab, got nil")
		}
	})

	t.Run("ignores parse errors during shell completion", func(t *testing.T) {
		set := newSet()
		if err := parseArgs(set, []string{"-a", "-ab"}, true); err != nil {
			t.Fatalf("expected nil error in shellComplete mode, got %v", err)
		}
		if got := set.Lookup("a").Value.String(); got != "true" {
			t.Fatalf("flag -a = %q, want \"true\"", got)
		}
	})
}
