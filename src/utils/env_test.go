package utils

import "testing"

func TestLookupEnvFallsBackToCrocName(t *testing.T) {
	t.Setenv("CROC_ENV_TEST", "legacy")
	if got, ok := LookupEnv("AKESI_ENV_TEST"); !ok || got != "legacy" {
		t.Fatalf("LookupEnv with only CROC_ set = %q, %v", got, ok)
	}
	t.Setenv("AKESI_ENV_TEST", "")
	if got, ok := LookupEnv("AKESI_ENV_TEST"); !ok || got != "" {
		t.Fatalf("LookupEnv with AKESI_ set = %q, %v; want the AKESI_ value", got, ok)
	}
	t.Setenv("AKESI_ENV_TEST", "current")
	if got := Getenv("AKESI_ENV_TEST"); got != "current" {
		t.Fatalf("Getenv = %q, want current", got)
	}
}

func TestLookupEnvWithoutEitherName(t *testing.T) {
	if got, ok := LookupEnv("AKESI_ENV_TEST_UNSET"); ok || got != "" {
		t.Fatalf("LookupEnv = %q, %v; want unset", got, ok)
	}
	t.Setenv("CROC_OTHER", "x")
	if _, ok := LookupEnv("OTHER"); ok {
		t.Fatal("LookupEnv must only fall back for AKESI_ names")
	}
}
