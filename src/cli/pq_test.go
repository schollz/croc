package cli

import (
	"fmt"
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
	// Keep the background update check from writing its cache during cleanup.
	t.Setenv("CROC_DO_CHECK", "0")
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

func TestExplicitCurveSelectsSPAKE2(t *testing.T) {
	for _, receive := range []bool{false, true} {
		for _, test := range []struct {
			name       string
			args       []string
			remembered croc.Options
			want       pakekey.Mode
			curve      string
			wantError  string
		}{
			{name: "default stays auto", want: pakekey.ModeAuto, curve: "p384"},
			{name: "explicit default curve", args: []string{"--curve", "p384"}, want: pakekey.ModeSPAKE2, curve: "p384"},
			{name: "custom curve", args: []string{"--curve", "p521"}, want: pakekey.ModeSPAKE2, curve: "p521"},
			{name: "explicit auto", args: []string{"--pake", "auto", "--curve", "p521"}, want: pakekey.ModeSPAKE2, curve: "p521"},
			{name: "explicit SPAKE2", args: []string{"--pake", "spake2", "--curve", "p521"}, want: pakekey.ModeSPAKE2, curve: "p521"},
			{name: "curve overrides remembered PQ", args: []string{"--curve", "p521"}, remembered: croc.Options{PAKE: pakekey.ModePQ, Curve: "p256"}, want: pakekey.ModeSPAKE2, curve: "p521"},
			{name: "remembered PQ stays PQ", remembered: croc.Options{PAKE: pakekey.ModePQ}, want: pakekey.ModePQ, curve: "p384"},
			{name: "remembered curve stays auto", remembered: croc.Options{Curve: "p521"}, want: pakekey.ModeAuto, curve: "p521"},
			{name: "PQ allows remembered curve", args: []string{"--pake", "pq"}, remembered: croc.Options{Curve: "p521"}, want: pakekey.ModePQ, curve: "p521"},
			{name: "conflicting explicit requirements", args: []string{"--pake", "pq", "--curve", "p521"}, wantError: "--curve is only available"},
			{name: "invalid mode stays invalid", args: []string{"--pake", "unknown", "--curve", "p521"}, wantError: "invalid PAKE mode"},
		} {
			t.Run(fmt.Sprintf("%s/receive=%v", test.name, receive), func(t *testing.T) {
				app := newApp()
				app.Action = func(ctx *cli.Context) error {
					options := croc.Options{PAKE: pakekey.Mode(ctx.String("pake")), Curve: ctx.String("curve")}
					if receive {
						applyRememberedReceiveOptions(ctx, &options, test.remembered)
					} else {
						applyRememberedSendOptions(ctx, &options, test.remembered)
					}
					if err := validateTransferPakeOptions(ctx, &options); err != nil {
						return err
					}
					require.Equal(t, test.want, options.PAKE)
					require.Equal(t, test.curve, options.Curve)
					return nil
				}
				err := app.Run(append([]string{"croc"}, test.args...))
				if test.wantError != "" {
					require.ErrorContains(t, err, test.wantError)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}
