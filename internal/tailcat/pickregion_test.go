// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build !js

package tailcat

import (
	"context"
	"testing"

	"tailscale.com/net/netmon"
	"tailscale.com/tailcfg"
)

func TestPickBestRegionSkipsNilInterfaceStateWithoutPanic(t *testing.T) {
	dm := &tailcfg.DERPMap{
		Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{
			1: {RegionID: 1, Nodes: []*tailcfg.DERPNode{{Name: "1a", RegionID: 1, HostName: "derp.invalid"}}},
		},
	}
	rid, err := pickBestRegionWithNetMon(context.Background(), dm, &netmon.Monitor{})
	if err != nil || rid != 0 {
		t.Fatalf("got (%v, %v), want (0, nil)", rid, err)
	}
	rid, err = pickBestRegionWithNetMon(context.Background(), dm, nil)
	if err != nil || rid != 0 {
		t.Fatalf("got (%v, %v), want (0, nil)", rid, err)
	}
}
