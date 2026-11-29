package sas

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/schollz/croc/v11/src/pakekey"
)

func TestSharedVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		SharedKey, Salt, Room, Curve, Initiator, Responder, Root, SessionID string
		EncryptionKey, ConfirmationA, ConfirmationB                         string
		ReceiverConfirm, SenderConfirm                                      bool
		ReceiverNonce, SenderNonce, ReceiverCommit, SenderCommit, Hash      string
		Words                                                               [2]string
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	decode := func(s string) []byte {
		t.Helper()
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	check := func(got []byte, want string) {
		t.Helper()
		if hex.EncodeToString(got) != want {
			t.Fatalf("got %x, want %s", got, want)
		}
	}
	for _, v := range vectors {
		keys, err := pakekey.Derive(decode(v.SharedKey), pakekey.Context{
			Purpose: pakekey.PurposeTransfer, Room: v.Room, Curve: v.Curve,
			Initiator: decode(v.Initiator), Responder: decode(v.Responder), Salt: decode(v.Salt),
		})
		if err != nil {
			t.Fatal(err)
		}
		check(keys.SASRoot, v.Root)
		check(keys.SessionID, v.SessionID)
		check(keys.EncryptionKey, v.EncryptionKey)
		check(keys.ConfirmationA, v.ConfirmationA)
		check(keys.ConfirmationB, v.ConfirmationB)
		for _, role := range []string{"receiver", "sender"} {
			confirm, nonce, want := v.ReceiverConfirm, v.ReceiverNonce, v.ReceiverCommit
			if role == "sender" {
				confirm, nonce, want = v.SenderConfirm, v.SenderNonce, v.SenderCommit
			}
			commit, err := Commitment(keys.SessionID, role, confirm, decode(nonce))
			if err != nil {
				t.Fatal(err)
			}
			check(commit, want)
		}
		hash, err := Hash(keys.SASRoot, keys.SessionID, v.ReceiverConfirm, v.SenderConfirm, decode(v.ReceiverNonce), decode(v.SenderNonce))
		if err != nil {
			t.Fatal(err)
		}
		check(hash, v.Hash)
		words, err := Words(hash)
		if err != nil || words != v.Words {
			t.Fatalf("words %v, error %v", words, err)
		}
	}
}

func TestWordListOrdering(t *testing.T) {
	for _, tc := range []struct {
		bytes []byte
		want  [2]string
	}{
		{[]byte{0, 0}, [2]string{"aardvark", "adroitness"}},
		{[]byte{255, 255}, [2]string{"zulu", "yucatan"}},
	} {
		got, err := Words(tc.bytes)
		if err != nil || got != tc.want {
			t.Fatalf("got %v, err %v", got, err)
		}
	}
	if _, err := Words(nil); err == nil {
		t.Fatal("accepted truncated SAS")
	}
	if _, err := Commitment(make([]byte, 32), "invalid", false, make([]byte, 32)); err == nil {
		t.Fatal("accepted invalid role")
	}
}
