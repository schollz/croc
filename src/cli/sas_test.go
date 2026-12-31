package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/utils"
)

func TestSASRequiresExplicitYes(t *testing.T) {
	for _, answer := range []string{"y", "Y", "yes", "YES", " yes "} {
		if !utils.IsAffirmative(answer) {
			t.Errorf("refused %q", answer)
		}
	}
	for _, answer := range []string{"", " ", "n", "no", "true", "yes please"} {
		if utils.IsAffirmative(answer) {
			t.Errorf("approved %q", answer)
		}
	}
}

func TestSASPromptUsesCapturedTerminal(t *testing.T) {
	var output bytes.Buffer
	verify := newSASTerminalVerifier(&output)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	approved, err := verify(ctx, croc.SASChallenge{Words: [2]string{"aardvark", "adroitness"}})
	if approved || err == nil {
		t.Fatal("cancelled verification was accepted")
	}
	if !strings.Contains(output.String(), "Verification words: aardvark adroitness") || !strings.Contains(output.String(), "Do both words match? (y/N)") {
		t.Fatalf("missing terminal prompt: %q", output.String())
	}
}

func TestStoredTransfersRejectConfirmBeforeIO(t *testing.T) {
	t.Setenv("CROC_CONFIG_DIR", t.TempDir())
	// The background version check can write its cache during TempDir cleanup.
	// This test only exercises stored-transfer validation.
	t.Setenv("CROC_DO_CHECK", "0")
	for _, args := range [][]string{
		{"croc", "--confirm", "store", "missing.txt"},
		{"croc", "--confirm", "send", "--store", "missing.txt"},
	} {
		if err := newApp().RunContext(t.Context(), args); err == nil || !strings.Contains(err.Error(), "--confirm is only supported for live transfers") {
			t.Errorf("%v: %v", args, err)
		}
	}
	t.Setenv("CROC_STORE_TOKEN", "invalid-token")
	if err := newApp().RunContext(t.Context(), []string{"croc", "--confirm"}); err == nil || !strings.Contains(err.Error(), "--confirm is only supported for live transfers") {
		t.Fatalf("stored receive: %v", err)
	}
}
