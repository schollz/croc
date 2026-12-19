package cli

import (
	"io"
	"slices"
	"testing"
)

func TestUseShortOptionHandlingSkipsFlagValuesAndPreservesCallerArgs(t *testing.T) {
	newTestApp := func(gotF *string, gotA, gotB *bool, gotArgs *[]string) *App {
		app := NewApp()
		app.Writer = io.Discard
		app.ErrWriter = io.Discard
		app.UseShortOptionHandling = true
		app.Flags = []Flag{
			&StringFlag{Name: "f"},
			&BoolFlag{Name: "a"},
			&BoolFlag{Name: "b"},
		}
		app.Action = func(c *Context) error {
			*gotF = c.String("f")
			*gotA = c.Bool("a")
			*gotB = c.Bool("b")
			*gotArgs = append([]string(nil), c.Args().Slice()...)
			return nil
		}
		return app
	}

	t.Run("flag value matches combined short option name", func(t *testing.T) {
		var gotF string
		var gotA, gotB bool
		var gotArgs []string
		app := newTestApp(&gotF, &gotA, &gotB, &gotArgs)

		args := []string{"app", "-f", "ab", "-ab"}
		orig := slices.Clone(args)
		if err := app.Run(args); err != nil {
			t.Fatalf("Run(%v) returned error: %v", orig, err)
		}
		if gotF != "ab" || !gotA || !gotB || len(gotArgs) != 0 {
			t.Fatalf("got f=%q a=%v b=%v args=%v; want f=\"ab\" a=true b=true args=[]", gotF, gotA, gotB, gotArgs)
		}
		if !slices.Equal(args, orig) {
			t.Fatalf("Run mutated caller args: got %v, want %v", args, orig)
		}
	})

	t.Run("flag value equals combined short option token", func(t *testing.T) {
		var gotF string
		var gotA, gotB bool
		var gotArgs []string
		app := newTestApp(&gotF, &gotA, &gotB, &gotArgs)

		args := []string{"app", "-f", "-ab", "-ab"}
		orig := slices.Clone(args)
		if err := app.Run(args); err != nil {
			t.Fatalf("Run(%v) returned error: %v", orig, err)
		}
		if gotF != "-ab" || !gotA || !gotB || len(gotArgs) != 0 {
			t.Fatalf("got f=%q a=%v b=%v args=%v; want f=\"-ab\" a=true b=true args=[]", gotF, gotA, gotB, gotArgs)
		}
		if !slices.Equal(args, orig) {
			t.Fatalf("Run mutated caller args: got %v, want %v", args, orig)
		}
	})

	t.Run("flag value uses double-dash prefix", func(t *testing.T) {
		var gotF string
		var gotA, gotB bool
		var gotArgs []string
		app := newTestApp(&gotF, &gotA, &gotB, &gotArgs)

		args := []string{"app", "-f", "--ab", "-ab"}
		if err := app.Run(args); err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
		if gotF != "--ab" || !gotA || !gotB {
			t.Fatalf("got f=%q a=%v b=%v; want f=\"--ab\" a=true b=true", gotF, gotA, gotB)
		}
	})

	t.Run("double-dash undefined flag still fails", func(t *testing.T) {
		var gotF string
		var gotA, gotB bool
		var gotArgs []string
		app := newTestApp(&gotF, &gotA, &gotB, &gotArgs)

		if err := app.Run([]string{"app", "--ab", "-ab"}); err == nil {
			t.Fatal("expected error for undefined --ab flag, got nil")
		}
	})

	t.Run("arguments after terminator are not split and caller slice is not mutated", func(t *testing.T) {
		var gotF string
		var gotA, gotB bool
		var gotArgs []string
		app := newTestApp(&gotF, &gotA, &gotB, &gotArgs)

		args := append(make([]string, 0, 8), "app", "-ab", "--", "-ab")
		orig := slices.Clone(args)
		if err := app.Run(args); err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
		if !gotA || !gotB || !slices.Equal(gotArgs, []string{"-ab"}) {
			t.Fatalf("got a=%v b=%v args=%v; want a=true b=true args=[\"-ab\"]", gotA, gotB, gotArgs)
		}
		if !slices.Equal(args, orig) {
			t.Fatalf("Run mutated caller args: got %v, want %v", args, orig)
		}
	})
}
