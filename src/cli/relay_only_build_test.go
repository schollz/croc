//go:build akesi_no_tailcat || croc_no_tailcat

package cli

import (
	"testing"

	"github.com/homura-ai/akesi/src/akesi"
)

func TestRelayOnlySendTransportNormalizesRememberedDERP(t *testing.T) {
	options := akesi.Options{Transport: akesi.TransportDERP}
	downgraded, err := resolveSendTransport(&options)
	if err != nil {
		t.Fatal(err)
	}
	if options.Transport != akesi.TransportRelay || !downgraded {
		t.Fatalf("resolved transport = (%q, %t); want (relay, true)", options.Transport, downgraded)
	}
}
