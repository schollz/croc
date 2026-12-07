package cli

import (
	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/stretchr/testify/require"
	"os"
	"testing"
)

func TestPAKEModeDefaultRememberedAndExplicit(t *testing.T) {
	for _, receive := range []bool{false, true} {
		for _, test := range []struct {
			explicit         string
			remembered, want pakekey.Mode
		}{
			{"", "", pakekey.ModeAuto}, {"", pakekey.ModePQ, pakekey.ModePQ}, {"spake2", pakekey.ModePQ, pakekey.ModeSPAKE2}, {"pq", pakekey.ModeSPAKE2, pakekey.ModePQ},
		} {
			app := newApp()
			app.Action = func(ctx *cli.Context) error {
				options := croc.Options{PAKE: pakekey.Mode(ctx.String("pake"))}
				remembered := croc.Options{PAKE: test.remembered}
				if receive {
					applyRememberedReceiveOptions(ctx, &options, remembered)
				} else {
					applyRememberedSendOptions(ctx, &options, remembered)
				}
				require.Equal(t, test.want, options.PAKE)
				return nil
			}
			args := []string{"croc"}
			if test.explicit != "" {
				args = append(args, "--pake", test.explicit)
			}
			require.NoError(t, app.Run(args))
		}
	}
}

func TestPQRejectsUnsupportedUsesBeforeConnecting(t *testing.T) {
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	t.Setenv("CROC_SECRET", "")
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--pake", "unknown", "send"}, "invalid PAKE mode"},
		{[]string{"--pake", "unknown"}, "invalid PAKE mode"},
		{[]string{"--pake", "pq", "--curve", "p384", "send"}, "--curve is only available"},
		{[]string{"--pake", "pq", "--curve", "p384"}, "--curve is only available"},
		{[]string{"--pake", "pq", "store"}, "only supported for live"},
		{[]string{"--pake", "pq", "ssh"}, "not SSH"},
	} {
		t.Run(test.want+"/"+test.args[len(test.args)-1], func(t *testing.T) {
			app := newApp()
			app.Writer = os.Stderr
			err := app.Run(append([]string{"croc"}, test.args...))
			require.ErrorContains(t, err, test.want)
		})
	}
	t.Setenv("CROC_STORE_TOKEN", "croc-store-v1.invalid")
	require.ErrorContains(t, newApp().Run([]string{"croc", "--pake", "pq"}), "only supported for live")
}

func TestRememberedPQRejectsExplicitCurve(t *testing.T) {
	for _, receive := range []bool{false, true} {
		app := newApp()
		app.Action = func(ctx *cli.Context) error {
			options := croc.Options{PAKE: pakekey.ModeSPAKE2, Curve: ctx.String("curve")}
			remembered := croc.Options{PAKE: pakekey.ModePQ}
			if receive {
				applyRememberedReceiveOptions(ctx, &options, remembered)
			} else {
				applyRememberedSendOptions(ctx, &options, remembered)
			}
			return validateTransferPakeOptions(ctx, &options)
		}
		require.ErrorContains(t, app.Run([]string{"croc", "--curve", "p521"}), "--curve is only available")
	}
}
