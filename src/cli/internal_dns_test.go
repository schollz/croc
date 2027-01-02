package cli

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/models"
	"github.com/stretchr/testify/require"
)

func TestGetInternalDNSConfigFile(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CROC_CONFIG_DIR", configDir)

	fname, err := getInternalDNSConfigFile(false)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(configDir, "internal-dns"), fname)

	t.Setenv("CROC_CONFIG_DIR", "")
	fname, err = getInternalDNSConfigFile(false)
	require.NoError(t, err)
	require.Empty(t, fname)
}

func TestInternalDNSResolution(t *testing.T) {
	tests := []struct {
		name           string
		initialSaved   bool
		args           []string
		wantInternal   bool
		wantSavedAfter bool
	}{
		{
			name:           "defaults to false without saved marker",
			args:           []string{"send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "no flags preserves and uses saved marker",
			initialSaved:   true,
			args:           []string{"send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
		{
			name:           "explicit internal-dns enables without saving",
			args:           []string{"--internal-dns", "send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: false,
		},
		{
			name:           "explicit internal-dns=false overrides saved marker without deleting it",
			initialSaved:   true,
			args:           []string{"--internal-dns=false", "send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: true,
		},
		{
			name:           "single-dash explicit boolean values work",
			args:           []string{"-internal-dns=true", "-remember=true", "send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: false,
		},
		{
			name:           "remember without internal-dns resolves false",
			initialSaved:   true,
			args:           []string{"--remember", "send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: true,
		},
		{
			name:           "internal-dns before remember resolves true",
			args:           []string{"--internal-dns", "--remember", "send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: false,
		},
		{
			name:           "remember before internal-dns resolves true",
			args:           []string{"--remember", "--internal-dns", "send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: false,
		},
		{
			name:           "remember before internal-dns=false resolves false",
			initialSaved:   true,
			args:           []string{"--remember", "--internal-dns=false", "send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: true,
		},
		{
			name:           "internal-dns=false before remember resolves false",
			initialSaved:   true,
			args:           []string{"--internal-dns=false", "--remember", "send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: true,
		},
		{
			name:           "flags after double-dash are ignored",
			args:           []string{"send", "--", "--remember", "--internal-dns"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := models.INTERNAL_DNS
			t.Cleanup(func() { models.INTERNAL_DNS = old })

			configDir := t.TempDir()
			t.Setenv("CROC_CONFIG_DIR", configDir)
			marker := filepath.Join(configDir, "internal-dns")
			if tt.initialSaved {
				require.NoError(t, os.WriteFile(marker, nil, 0o600))
			}

			app := newApp()
			app.Writer = io.Discard
			app.ErrWriter = io.Discard
			var observed bool
			app.Command("send").Action = func(*cli.Context) error {
				observed = models.INTERNAL_DNS
				return nil
			}
			require.NoError(t, app.Run(append([]string{"croc"}, tt.args...)))
			require.Equal(t, tt.wantInternal, observed)
			_, err := os.Stat(marker)
			require.Equal(t, tt.wantSavedAfter, err == nil)
		})
	}
}

func TestInternalDNSPersistence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "payload.txt")
	require.NoError(t, os.WriteFile(file, []byte("data"), 0o600))

	modes := []struct {
		name      string
		extraArgs []string
	}{
		{name: "send", extraArgs: []string{"send", "--no-local", file}},
		{name: "receive"},
	}

	tests := []struct {
		name           string
		initialSaved   bool
		globalFlags    []string
		wantInternal   bool
		wantSavedAfter bool
	}{
		{
			name:           "remember without internal-dns does not enable or save it",
			globalFlags:    []string{"--remember"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "remember without internal-dns clears previously saved marker",
			initialSaved:   true,
			globalFlags:    []string{"--remember"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "internal-dns before remember saves marker",
			globalFlags:    []string{"--internal-dns", "--remember"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
		{
			name:           "remember before internal-dns saves marker",
			globalFlags:    []string{"--remember", "--internal-dns"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
		{
			name:           "remember before internal-dns=false clears marker",
			initialSaved:   true,
			globalFlags:    []string{"--remember", "--internal-dns=false"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "internal-dns=false before remember clears marker",
			initialSaved:   true,
			globalFlags:    []string{"--internal-dns=false", "--remember"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "explicit internal-dns=false without remember preserves saved marker",
			initialSaved:   true,
			globalFlags:    []string{"--internal-dns=false"},
			wantInternal:   false,
			wantSavedAfter: true,
		},
		{
			name:           "single-dash explicit true values save marker",
			globalFlags:    []string{"-internal-dns=true", "-remember=true"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
	}

	for _, mode := range modes {
		for _, tt := range tests {
			t.Run(mode.name+"/"+tt.name, func(t *testing.T) {
				old := models.INTERNAL_DNS
				t.Cleanup(func() { models.INTERNAL_DNS = old })
				t.Chdir(t.TempDir())

				configDir := t.TempDir()
				t.Setenv("CROC_CONFIG_DIR", configDir)
				t.Setenv("CROC_DO_CHECK", "0")
				t.Setenv("CROC_SECRET", "1234-internal-dns-test")
				t.Setenv("CROC_STORE_TOKEN", "")

				marker := filepath.Join(configDir, "internal-dns")
				if tt.initialSaved {
					require.NoError(t, os.WriteFile(marker, nil, 0o600))
				}

				// The relay is unreachable so both send and receive reach config
				// persistence right before dialing and fail immediately afterwards.
				args := []string{"croc"}
				args = append(args, tt.globalFlags...)
				args = append(args, "--yes", "--ignore-stdin", "--disable-clipboard",
					"--relay", "127.0.0.1:1", "--ip", "127.0.0.1:1")
				args = append(args, mode.extraArgs...)

				app := newApp()
				app.Writer = io.Discard
				app.ErrWriter = io.Discard
				require.Error(t, app.Run(args))

				require.Equal(t, tt.wantInternal, models.INTERNAL_DNS)
				info, err := os.Stat(marker)
				require.Equal(t, tt.wantSavedAfter, err == nil)
				if tt.wantSavedAfter && runtime.GOOS != "windows" {
					require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
				}
			})
		}
	}
}

func TestInternalDNSRejectedAndHelpCommandsPreserveSavedMarker(t *testing.T) {
	tests := []struct {
		name           string
		initialSaved   bool
		args           []string
		wantErrContain string
		wantSavedAfter bool
	}{
		{
			name:           "remember with unknown global flag preserves saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "--unknown-option"},
			wantErrContain: "unknown-option",
			wantSavedAfter: true,
		},
		{
			name:           "remember and internal-dns with unknown global flag does not create marker",
			initialSaved:   false,
			args:           []string{"--remember", "--internal-dns", "--unknown-option"},
			wantErrContain: "unknown-option",
			wantSavedAfter: false,
		},
		{
			name:           "remember with unknown subcommand flag preserves saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "send", "--unknown-option"},
			wantErrContain: "unknown-option",
			wantSavedAfter: true,
		},
		{
			name:           "remember send missing file argument preserves saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "--ignore-stdin", "--relay", "127.0.0.1:1", "send"},
			wantErrContain: "must specify file",
			wantSavedAfter: true,
		},
		{
			name:           "remember send invalid transport preserves saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "--ignore-stdin", "send", "--transport", "bogus", "file.txt"},
			wantErrContain: "invalid transport",
			wantSavedAfter: true,
		},
		{
			name:           "remember invalid pake preserves saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "--pake", "bogus"},
			wantErrContain: "invalid",
			wantSavedAfter: true,
		},
		{
			name:           "help with remember preserves saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "--help"},
			wantSavedAfter: true,
		},
		{
			name:           "help with remember and internal-dns does not create marker",
			initialSaved:   false,
			args:           []string{"--remember", "--internal-dns", "--help"},
			wantSavedAfter: false,
		},
		{
			name:           "subcommand help with remember preserves saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "send", "--help"},
			wantSavedAfter: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := models.INTERNAL_DNS
			t.Cleanup(func() { models.INTERNAL_DNS = old })

			configDir := t.TempDir()
			t.Setenv("CROC_CONFIG_DIR", configDir)
			t.Setenv("CROC_DO_CHECK", "0")
			marker := filepath.Join(configDir, "internal-dns")
			if tt.initialSaved {
				require.NoError(t, os.WriteFile(marker, nil, 0o600))
			}

			app := newApp()
			app.Writer = io.Discard
			app.ErrWriter = io.Discard
			err := app.Run(append([]string{"croc"}, tt.args...))
			if tt.wantErrContain != "" {
				require.Error(t, err)
				require.True(t, strings.Contains(err.Error(), tt.wantErrContain), "error %q does not contain %q", err.Error(), tt.wantErrContain)
			} else {
				require.NoError(t, err)
			}
			_, statErr := os.Stat(marker)
			require.Equal(t, tt.wantSavedAfter, statErr == nil)
		})
	}
}

func TestReceiveRememberInternalDNSWithOutFlagAndRelativeConfigDir(t *testing.T) {
	old := models.INTERNAL_DNS
	t.Cleanup(func() { models.INTERNAL_DNS = old })

	baseDir := t.TempDir()
	outDir := filepath.Join(baseDir, "out")
	require.NoError(t, os.MkdirAll(outDir, 0o755))
	t.Chdir(baseDir)

	t.Setenv("CROC_CONFIG_DIR", "rel-config")
	t.Setenv("CROC_DO_CHECK", "0")
	t.Setenv("CROC_SECRET", "1234-internal-dns-out-test")
	t.Setenv("CROC_STORE_TOKEN", "")

	app := newApp()
	app.Writer = io.Discard
	app.ErrWriter = io.Discard
	err := app.Run([]string{
		"croc", "--remember", "--internal-dns", "--yes", "--ignore-stdin", "--disable-clipboard",
		"--out", outDir, "--relay", "127.0.0.1:1", "--ip", "127.0.0.1:1",
	})
	require.Error(t, err)
	require.True(t, models.INTERNAL_DNS)
	_, statErr := os.Stat(filepath.Join(baseDir, "rel-config", "receive.json"))
	require.NoError(t, statErr)
	_, statErr = os.Stat(filepath.Join(baseDir, "rel-config", "internal-dns"))
	require.NoError(t, statErr)
}
