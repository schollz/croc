package croc

import (
	"bytes"
	"github.com/schollz/croc/v11/src/message"
	"github.com/schollz/croc/v11/src/pakekey"
	"os"
	"strings"
	"testing"
)

func TestPQIncompatibleAndWrongCodeTransfers(t *testing.T) {
	for _, scenario := range []string{"wrong code", "PQ sender", "PQ receiver"} {
		t.Run(scenario, func(t *testing.T) {
			sender := Options{PAKE: pakekey.ModePQ, SharedSecret: "room-right-password", NoPrompt: true}
			receiver := Options{PAKE: pakekey.ModePQ, SharedSecret: "room-right-password", NoPrompt: true}
			switch scenario {
			case "wrong code":
				receiver.SharedSecret = "room-wrong-password"
			case "PQ sender":
				receiver.PAKE = pakekey.ModeSPAKE2
			case "PQ receiver":
				sender.PAKE = pakekey.ModeSPAKE2
			}
			dir, a, b := promptTransfer(t, map[string]string{"private-name.txt": "private contents"}, nil, sender, receiver)
			if a == nil || b == nil {
				t.Fatalf("incompatible transfer succeeded: %v / %v", a, b)
			}
			if scenario != "wrong code" && !strings.Contains(a.Error()+b.Error(), "mode mismatch") {
				t.Fatalf("no mode diagnostic: %v / %v", a, b)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Fatalf("rejected transfer wrote files: %v / %v", entries, err)
			}
		})
	}
}

func TestPQMetadataGateAndInvalidConfirmation(t *testing.T) {
	for _, sender := range []bool{false, true} {
		c := &Client{Options: Options{PAKE: pakekey.ModePQ, IsSender: sender}, pakeConfirmationPending: true, pakeKeys: pakekey.Keys{EncryptionKey: make([]byte, 32), ConfirmationA: bytes.Repeat([]byte{1}, 32), ConfirmationB: bytes.Repeat([]byte{2}, 32)}}
		for _, kind := range []message.Type{message.TypeFileInfo, message.TypeExternalIP, message.TypeRecipientReady} {
			payload, err := message.Encode(nil, message.Message{Type: kind})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.processMessage(payload, nil); err == nil {
				t.Fatalf("accepted %s before confirmation", kind)
			}
		}
		for _, m := range []message.Message{
			{Type: message.TypePAKEConfirm, Version: 3, Bytes: make([]byte, 32)},
			{Type: message.TypePAKEConfirm, Version: 2, Bytes: bytes.Repeat([]byte{1}, 32)},
			{Type: message.TypePAKEConfirm, Version: 3, Bytes: bytes.Repeat([]byte{1}, 32), Message: "injected"},
		} {
			if err := c.processMessagePakeConfirm(m, nil); err == nil {
				t.Fatal("accepted invalid confirmation")
			}
			if c.Key != nil || c.dataAEAD != nil {
				t.Fatal("activated unconfirmed key")
			}
		}
	}
}

func TestPQRejectsOutOfOrderAndReleasesCancelledState(t *testing.T) {
	c := &Client{Options: Options{PAKE: pakekey.ModePQ, IsSender: true}}
	if err := c.processMessagePQ(message.Message{Version: 3, Num: 3}); err == nil {
		t.Fatal("accepted early finish")
	}
	state, _, err := pakekey.StartPQ([]byte("password"), pakekey.PurposeTransfer, "room", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.pqInitiator = state
	c.clearPQHandshake()
	if c.pqInitiator != nil || c.pqResponder != nil {
		t.Fatal("retained cancelled state")
	}
	if _, _, err = state.Finish(pakekey.PQFrame{}); err == nil {
		t.Fatal("cancelled state reusable")
	}
}

func TestPQTransferWithoutWordConfirmation(t *testing.T) {
	dir, a, b := promptTransfer(t, map[string]string{"ordinary.txt": "hello PQ"}, nil, Options{PAKE: pakekey.ModePQ, NoPrompt: true}, Options{PAKE: pakekey.ModePQ, NoPrompt: true})
	if a != nil || b != nil {
		t.Fatalf("transfer: %v / %v", a, b)
	}
	got, err := os.ReadFile(dir + "/ordinary.txt")
	if err != nil || string(got) != "hello PQ" {
		t.Fatalf("contents: %q / %v", got, err)
	}
}

func TestAutoPAKETransfers(t *testing.T) {
	for _, modes := range [][2]pakekey.Mode{
		{"", ""}, {"", pakekey.ModePQ}, {pakekey.ModePQ, ""},
		{"", pakekey.ModeSPAKE2}, {pakekey.ModeSPAKE2, ""},
		{pakekey.ModeAuto, pakekey.ModeAuto}, {pakekey.ModePQ, pakekey.ModeAuto}, {pakekey.ModeAuto, pakekey.ModePQ},
		{pakekey.ModeSPAKE2, pakekey.ModeAuto}, {pakekey.ModeAuto, pakekey.ModeSPAKE2},
	} {
		t.Run(string(modes[0])+"/"+string(modes[1]), func(t *testing.T) {
			want := pakekey.ModePQ
			if modes[0] == pakekey.ModeSPAKE2 || modes[1] == pakekey.ModeSPAKE2 {
				want = pakekey.ModeSPAKE2
			}
			dir, a, b := promptTransfer(t, map[string]string{"auto.txt": "automatic mode"}, nil, Options{PAKE: modes[0], NoPrompt: true}, Options{PAKE: modes[1], NoPrompt: true}, func(s, r *Client) {
				if s.activePAKE != want || r.activePAKE != want {
					t.Errorf("selected modes = %s / %s, want %s", s.activePAKE, r.activePAKE, want)
				}
			})
			if a != nil || b != nil {
				t.Fatalf("transfer: %v / %v", a, b)
			}
			data, err := os.ReadFile(dir + "/auto.txt")
			if err != nil || string(data) != "automatic mode" {
				t.Fatalf("payload %q / %v", data, err)
			}
		})
	}
}
func TestPAKESelectionRejectsUnexpectedMessages(t *testing.T) {
	for _, policy := range []pakekey.Mode{pakekey.ModePQ, pakekey.ModeSPAKE2, pakekey.ModeAuto} {
		c := &Client{Options: Options{PAKE: policy}, activePAKE: pakekey.ModeSPAKE2, pakeUpgradeBinding: "bound"}
		if policy == pakekey.ModeAuto {
			c.pakeUpgradeRequested = true
		}
		if err := c.processMessagePakeSelect(message.Message{Type: message.TypePAKESelect, Version: 3, Message: pakekey.PQSuite}); err == nil {
			t.Fatal("accepted unoffered or repeated selection")
		}
	}
	c := &Client{Options: Options{PAKE: pakekey.ModeAuto}, activePAKE: pakekey.ModeSPAKE2, pakeUpgradeBinding: "bound"}
	if err := c.processMessagePakeSelect(message.Message{Type: message.TypePAKESelect, Version: 3, Message: pakekey.PQSuite, Bytes: []byte("injected")}); err == nil {
		t.Fatal("accepted malformed selection")
	}
}
