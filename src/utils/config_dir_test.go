package utils

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func isolateConfigHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{"AKESI_CONFIG_DIR", "CROC_CONFIG_DIR"} {
		t.Setenv(name, "") // restores the original value after the test
		os.Unsetenv(name)
	}
	t.Setenv("XDG_CONFIG_HOME", home)
	return home
}

func TestGetConfigDirUsesAkesiDirectory(t *testing.T) {
	home := isolateConfigHome(t)
	dir, err := GetConfigDir(true)
	if err != nil || dir != filepath.Join(home, "akesi") {
		t.Fatalf("GetConfigDir = %q, %v", dir, err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Fatalf("config dir = %v, %v", info, err)
	}
}

func TestGetConfigDirMigratesCrocSettings(t *testing.T) {
	home := isolateConfigHome(t)
	legacy := filepath.Join(home, "croc")
	if err := os.MkdirAll(filepath.Join(legacy, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "send.json"), []byte(`{"RelayPassword":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "nested", "best-relay"), []byte("1.getcroc.com:9009"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Reading without creating uses croc's directory in place.
	if dir, err := GetConfigDir(false); err != nil || dir != legacy {
		t.Fatalf("GetConfigDir(false) = %q, %v; want %q", dir, err, legacy)
	}

	dir, err := GetConfigDir(true)
	if err != nil || dir != filepath.Join(home, "akesi") {
		t.Fatalf("GetConfigDir(true) = %q, %v", dir, err)
	}
	for name, want := range map[string]struct {
		data string
		perm os.FileMode
	}{
		"send.json":         {`{"RelayPassword":"secret"}`, 0o600},
		"nested/best-relay": {"1.getcroc.com:9009", 0o644},
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want.data {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
		if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != want.perm {
			t.Fatalf("%s permissions = %v, want %v", name, info.Mode().Perm(), want.perm)
		}
	}
	if _, err := os.Stat(filepath.Join(legacy, "send.json")); err != nil {
		t.Fatalf("croc settings must stay in place: %v", err)
	}
	if again, err := GetConfigDir(false); err != nil || again != dir {
		t.Fatalf("after migration GetConfigDir(false) = %q, %v", again, err)
	}
}

func TestGetConfigDirKeepsUsingCrocDirectoryWhenCopyFails(t *testing.T) {
	home := isolateConfigHome(t)
	legacy := filepath.Join(home, "croc")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(legacy, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dir, err := GetConfigDir(true)
	if err != nil || dir != legacy {
		t.Fatalf("GetConfigDir = %q, %v; want %q", dir, err, legacy)
	}
	if _, err := os.Stat(filepath.Join(home, "akesi")); !os.IsNotExist(err) {
		t.Fatalf("partial akesi directory left behind: %v", err)
	}
}

func TestGetConfigDirEnvironmentOverride(t *testing.T) {
	isolateConfigHome(t)
	legacyOverride := filepath.Join(t.TempDir(), "from-croc")
	t.Setenv("CROC_CONFIG_DIR", legacyOverride)
	if dir, err := GetConfigDir(true); err != nil || dir != legacyOverride {
		t.Fatalf("CROC_CONFIG_DIR fallback = %q, %v", dir, err)
	}
	override := filepath.Join(t.TempDir(), "from-akesi")
	t.Setenv("AKESI_CONFIG_DIR", override)
	if dir, err := GetConfigDir(true); err != nil || dir != override {
		t.Fatalf("AKESI_CONFIG_DIR = %q, %v", dir, err)
	}
}
