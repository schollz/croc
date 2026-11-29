package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/schollz/croc/v11/src/croc"
	"github.com/schollz/croc/v11/src/termui"
	"github.com/schollz/croc/v11/src/utils"
)

// Capture the terminal before croc's legacy quiet mode redirects os.Stderr.
func newSASTerminalVerifier(output io.Writer) func(context.Context, croc.SASChallenge) (bool, error) {
	colorEnabled := false
	if terminal, ok := output.(*os.File); ok {
		output, colorEnabled = termui.Output(terminal)
	}
	return func(ctx context.Context, challenge croc.SASChallenge) (bool, error) {
		fmt.Fprintf(output, "\nVerification words: %s %s\nCompare these words with the other person over a trusted call or channel.\nDo both words match? (y/N) ",
			termui.Secret(challenge.Words[0], colorEnabled), termui.Secret(challenge.Words[1], colorEnabled))
		answer, err := utils.GetInputContext(ctx, "")
		return approvesSAS(answer) && err == nil, err
	}
}

func approvesSAS(answer string) bool {
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}
