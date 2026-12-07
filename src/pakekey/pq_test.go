package pakekey

import (
	"bytes"
	"github.com/schollz/pqpake"
	"testing"
)

func TestPQExchange(t *testing.T) {
	a, first, err := StartPQ([]byte("correct horse"), PurposeTransfer, "room", []string{"sas-v1"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Destroy()
	b, second, err := RespondPQ([]byte("correct horse"), PurposeTransfer, "room", first, []string{"bundle-v1"})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Destroy()
	third, ak, err := a.Finish(second)
	if err != nil {
		t.Fatal(err)
	}
	bk, err := b.Finish(third)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ak.EncryptionKey, bk.EncryptionKey) || !Confirm(ak.ConfirmationA, bk.ConfirmationA) || !Confirm(ak.ConfirmationB, bk.ConfirmationB) || !bytes.Equal(ak.SASRoot, bk.SASRoot) || !bytes.Equal(ak.SessionID, bk.SessionID) {
		t.Fatal("final keys do not match")
	}
	if Confirm(ak.ConfirmationA, bk.ConfirmationB) {
		t.Fatal("role confirmation keys overlap")
	}
	if _, _, err = a.Finish(second); err == nil {
		t.Fatal("initiator reusable")
	}
	if _, err = b.Finish(third); err == nil {
		t.Fatal("responder reusable")
	}
	fresh, frame, err := StartPQ([]byte("correct horse"), PurposeTransfer, "room", nil)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Destroy()
	if bytes.Equal(first.Nonce, frame.Nonce) {
		t.Fatal("reused nonce")
	}
	if _, _, err := fresh.Finish(second); err == nil {
		t.Fatal("cancelled state usable")
	}
	if ProtocolVersion != 2 || PQProtocolVersion != 3 {
		t.Fatal("legacy version changed")
	}
}

func TestPQFailureBinding(t *testing.T) {
	for _, test := range []string{"password", "room", "purpose", "first features", "second features", "first payload", "second payload", "third payload", "nonce", "suite", "version", "step", "third features", "truncation"} {
		t.Run(test, func(t *testing.T) {
			a, first, err := StartPQ([]byte("password"), PurposeTransfer, "room", []string{"sas-v1"})
			if err != nil {
				t.Fatal(err)
			}
			defer a.Destroy()
			password, room, purpose := "password", "room", PurposeTransfer
			switch test {
			case "password":
				password = "incorrect"
			case "room":
				room = "other"
			case "purpose":
				purpose = PurposeSSH
			case "first features":
				first.Features = nil
			case "first payload":
				first.Payload[len(first.Payload)-1] ^= 1
			case "suite":
				first.Suite = "unknown"
			case "version":
				first.Version = 2
			case "step":
				first.Step = 2
			}
			b, second, err := RespondPQ([]byte(password), purpose, room, first, []string{"sas-v1"})
			if err != nil {
				return
			}
			defer b.Destroy()
			switch test {
			case "second features":
				second.Features = nil
			case "second payload":
				second.Payload[len(second.Payload)-1] ^= 1
			case "nonce":
				second.Nonce[0] ^= 1
			case "truncation":
				second.Payload = second.Payload[:1]
			}
			third, ak, err := a.Finish(second)
			if err != nil {
				return
			}
			switch test {
			case "third payload":
				third.Payload[len(third.Payload)-1] ^= 1
			case "third features":
				third.Features = []string{"extra"}
			}
			bk, err := b.Finish(third)
			if err != nil {
				return
			}
			if Confirm(ak.ConfirmationA, bk.ConfirmationA) || Confirm(ak.ConfirmationB, bk.ConfirmationB) {
				t.Fatal("altered exchange authenticated")
			}
		})
	}
}

func TestPQKeyScheduleBindsWholeTranscript(t *testing.T) {
	frames := [3]PQFrame{}
	for i, n := range []int{99, 1759, 1600} {
		frames[i] = PQFrame{Version: PQProtocolVersion, Step: i + 1, Suite: PQSuite, Nonce: make([]byte, 32), Payload: make([]byte, n)}
	}
	result := pqpake.Result{}
	result.Key[0] = 1
	result.TranscriptHash[0] = 2
	original, err := DerivePQ(result, PurposeTransfer, "room", frames)
	if err != nil {
		t.Fatal(err)
	}
	for i := range frames {
		changed := frames
		changed[i] = frames[i].clone()
		changed[i].Payload[0] ^= 1
		keys, err := DerivePQ(result, PurposeTransfer, "room", changed)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(keys.EncryptionKey, original.EncryptionKey) || bytes.Equal(keys.SASRoot, original.SASRoot) || Confirm(keys.ConfirmationA, original.ConfirmationA) || Confirm(keys.ConfirmationB, original.ConfirmationB) || bytes.Equal(keys.SessionID, original.SessionID) {
			t.Fatal("frame not fully bound")
		}
	}
}
