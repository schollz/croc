package pakekey

import "testing"

func TestPQCapabilityBinding(t *testing.T) {
	offer := PQFrame{Version: 2, Nonce: []byte("p384"), Payload: []byte{1, 2, 3}, Features: []string{PQSupportFeature, "sas-v1"}}
	binding, err := PQUpgradeFeature(offer)
	if err != nil {
		t.Fatal(err)
	}
	if err = ValidatePQUpgrade([]string{PQSupportFeature, binding}, binding); err != nil {
		t.Fatal(err)
	}
	for _, features := range [][]string{nil, {binding, binding}, {binding + "changed"}} {
		if ValidatePQUpgrade(features, binding) == nil {
			t.Fatal("accepted missing or changed binding")
		}
	}
	if ValidatePQUpgrade([]string{binding}, "") == nil {
		t.Fatal("accepted unsolicited binding")
	}
	changed := offer.clone()
	changed.Payload[0] ^= 1
	other, err := PQUpgradeFeature(changed)
	if err != nil || other == binding {
		t.Fatal("payload omitted from binding")
	}
	changed = offer.clone()
	changed.Features = []string{PQSupportFeature, "different"}
	other, err = PQUpgradeFeature(changed)
	if err != nil || other == binding {
		t.Fatal("features omitted from binding")
	}
	changed = offer.clone()
	changed.Features = nil
	if _, err = PQUpgradeFeature(changed); err == nil {
		t.Fatal("upgraded incapable peer")
	}
}
