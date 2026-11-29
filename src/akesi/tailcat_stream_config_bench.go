//go:build akesi_tailcat_bench

package akesi

import (
	"strconv"
	"strings"

	"github.com/homura-ai/akesi/src/tailcattransport"
)

// tailcatStreamBuildCount is overridden with -ldflags -X for benchmark builds.
var tailcatStreamBuildCount = "8"

func tailcatBuildConfig() tailcattransport.Config {
	count, err := strconv.Atoi(strings.TrimSpace(tailcatStreamBuildCount))
	if err != nil || count < tailcattransport.MinStreamCount || count > tailcattransport.MaxStreamCount {
		count = 8
	}
	return tailcattransport.Config{StreamCount: count}
}
