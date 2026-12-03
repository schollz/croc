package hybrid

import (
	"bytes"
	"crypto/mlkem"
	"encoding/hex"
	"encoding/json"
	"os"
	"sync"
	"testing"

	"github.com/schollz/croc/v11/src/pakekey"
)

func mustNew(t testing.TB, role int, purpose, room, password string) *Handshake {
	t.Helper()
	h, e := New([]byte(password), role, Curve, purpose, room)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.Close)
	return h
}
func pending(t testing.TB, purpose string) (*Handshake, *Handshake, []byte) {
	t.Helper()
	a := mustNew(t, 0, purpose, "room", "password")
	b := mustNew(t, 1, purpose, "room", "password")
	offer, e := a.Offer([]string{"sas-v1"})
	if e != nil {
		t.Fatal(e)
	}
	response, e := b.Exchange(offer, []string{"sas-v1"}, nil)
	if e != nil {
		t.Fatal(e)
	}
	tag, e := a.Exchange(response, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	return a, b, tag
}
func outputs(k pakekey.Keys) [][]byte {
	return [][]byte{k.EncryptionKey, k.ConfirmationA, k.ConfirmationB, k.SASRoot, k.SessionID}
}
func TestMutualConfirmationAndPurposes(t *testing.T) {
	for _, purpose := range []string{pakekey.PurposeTransfer, pakekey.PurposeLocalProbe, pakekey.PurposeSSH} {
		t.Run(purpose, func(t *testing.T) {
			a, b, tag := pending(t, purpose)
			if _, e := a.Keys(); e == nil {
				t.Fatal("A keys exposed before B confirmation")
			}
			if _, e := b.Keys(); e == nil {
				t.Fatal("B keys exposed before A confirmation")
			}
			reply, e := b.Confirm(tag)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = a.Confirm(reply); e != nil {
				t.Fatal(e)
			}
			ak, e := a.Keys()
			if e != nil {
				t.Fatal(e)
			}
			bk, e := b.Keys()
			if e != nil {
				t.Fatal(e)
			}
			for i, out := range outputs(ak) {
				if !bytes.Equal(out, outputs(bk)[i]) {
					t.Fatalf("output %d mismatch", i)
				}
			}
			if a.p != nil || a.dk != nil || b.p != nil || a.keys.EncryptionKey != nil {
				t.Fatal("ephemeral references retained")
			}
			if _, e = a.Keys(); e == nil {
				t.Fatal("reused completed context")
			}
		})
	}
}
func TestWrongPasswordContextAndReplay(t *testing.T) {
	for _, which := range []string{"password", "room", "purpose"} {
		t.Run(which, func(t *testing.T) {
			a := mustNew(t, 0, pakekey.PurposeTransfer, "room", "password")
			pw, room, purpose := "password", "room", pakekey.PurposeTransfer
			switch which {
			case "password":
				pw = "wrong"
			case "room":
				room = "other"
			case "purpose":
				purpose = pakekey.PurposeSSH
			}
			b := mustNew(t, 1, purpose, room, pw)
			offer, _ := a.Offer(nil)
			response, e := b.Exchange(offer, nil, nil)
			if e != nil {
				t.Fatal(e)
			}
			tag, e := a.Exchange(response, nil, nil)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = b.Confirm(tag); e == nil {
				t.Fatal("accepted changed context")
			}
			if _, e = b.Keys(); e == nil {
				t.Fatal("keys after failure")
			}
		})
	}
	a, b, tag := pending(t, pakekey.PurposeTransfer)
	if _, e := a.Confirm(tag); e == nil {
		t.Fatal("reflection accepted")
	}
	_, b2, _ := pending(t, pakekey.PurposeTransfer)
	if _, e := b2.Confirm(tag); e == nil {
		t.Fatal("replay into fresh attempt accepted")
	}
	b.Close()
	if _, e := b.Confirm(tag); e == nil {
		t.Fatal("closed context accepted")
	}
}
func TestTamperingAndWireBounds(t *testing.T) {
	for _, field := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8} {
		t.Run(string(rune('0'+field)), func(t *testing.T) {
			a := mustNew(t, 0, pakekey.PurposeTransfer, "room", "password")
			b := mustNew(t, 1, pakekey.PurposeTransfer, "room", "password")
			offer, _ := a.Offer(nil)
			fields, _ := unframe(offer, 9)
			fields[field] = append([]byte(nil), fields[field]...)
			if len(fields[field]) == 0 {
				fields[field] = []byte{1}
			} else {
				fields[field][0] ^= 1
			}
			response, e := b.Exchange(frame(fields...), nil, nil)
			if e == nil {
				tag, e := a.Exchange(response, nil, nil)
				if e == nil {
					_, e = b.Confirm(tag)
				}
				if e == nil {
					t.Fatal("tampering authenticated")
				}
			}
			if _, e = b.Keys(); e == nil {
				t.Fatal("keys after tampering")
			}
		})
	}
	for _, mutation := range []string{"empty", "truncated", "trailing", "overlong", "duplicate-json", "unknown-json", "short-kem", "noncanonical-key", "features", "role", "pake-role", "missing-role"} {
		t.Run(mutation, func(t *testing.T) {
			a := mustNew(t, 0, pakekey.PurposeTransfer, "room", "password")
			b := mustNew(t, 1, pakekey.PurposeTransfer, "room", "password")
			wire, _ := a.Offer(nil)
			f, _ := unframe(wire, 9)
			switch mutation {
			case "empty":
				wire = nil
			case "truncated":
				wire = wire[:len(wire)-1]
			case "trailing":
				wire = append(wire, 0)
			case "overlong":
				wire = make([]byte, MaxEnvelope+1)
			case "duplicate-json":
				f[5] = []byte(`{"Role":0,"Role":0}`)
				wire = frame(f...)
			case "unknown-json":
				f[5] = []byte(`{"Role":0,"oops":0}`)
				wire = frame(f...)
			case "short-kem":
				f[6] = f[6][:1183]
				wire = frame(f...)
			case "noncanonical-key":
				f[6] = bytes.Repeat([]byte{255}, 1184)
				wire = frame(f...)
			case "features":
				f[8] = frame([]byte("sas-v1"))
				wire = frame(f...)
			case "pake-role":
				f[5] = bytes.Replace(f[5], []byte(`"Role":0`), []byte(`"Role":2`), 1)
				wire = frame(f...)
			case "missing-role":
				f[5] = []byte(`{}`)
				wire = frame(f...)
			case "role":
				f[4] = []byte{1}
				wire = frame(f...)
			}
			if _, e := b.Exchange(wire, nil, nil); e == nil {
				t.Fatal("accepted invalid wire")
			}
			if b.p != nil || b.dk != nil || b.stage != -1 {
				t.Fatal("failure retained ephemeral state")
			}
		})
	}
}
func TestImplicitRejectionAndResponseBinding(t *testing.T) {
	for _, field := range []int{5, 6, 7, 8} {
		t.Run(string(rune('0'+field)), func(t *testing.T) {
			a := mustNew(t, 0, pakekey.PurposeTransfer, "room", "password")
			b := mustNew(t, 1, pakekey.PurposeTransfer, "room", "password")
			offer, _ := a.Offer(nil)
			response, _ := b.Exchange(offer, nil, nil)
			f, _ := unframe(response, 9)
			f[field] = bytes.Clone(f[field])
			if field == 8 {
				f[field] = frame([]byte("stripped"))
			} else if field == 5 {
				f[field] = append(f[field], ' ')
			} else {
				f[field][0] ^= 1
			}
			tag, e := a.Exchange(frame(f...), nil, nil)
			if field == 6 && e != nil {
				t.Fatalf("sized ciphertext must reach confirmation (implicit rejection): %v", e)
			}
			if e == nil {
				if _, e = b.Confirm(tag); e == nil {
					t.Fatal("changed response confirmed")
				}
			}
			if _, e = a.Keys(); e == nil {
				t.Fatal("application keys before confirmation")
			}
		})
	}
}
func TestOrderCleanupAndFreshness(t *testing.T) {
	a, b, tag := pending(t, pakekey.PurposeTransfer)
	if _, e := b.Exchange(nil, nil, nil); e == nil {
		t.Fatal("duplicate exchange")
	}
	if b.stage != -1 {
		t.Fatal("duplicate did not close")
	}
	a.Close()
	if a.p != nil || a.dk != nil || a.keys.EncryptionKey != nil {
		t.Fatal("cancel retained state")
	}
	if _, e := a.Confirm(tag); e == nil {
		t.Fatal("late confirmation")
	}
	a1 := mustNew(t, 0, pakekey.PurposeTransfer, "room", "password")
	a2 := mustNew(t, 0, pakekey.PurposeTransfer, "room", "password")
	o1, _ := a1.Offer(nil)
	o2, _ := a2.Offer(nil)
	q1, _ := parse(o1, 0, nil)
	q2, _ := parse(o2, 0, nil)
	if bytes.Equal(q1.kem, q2.kem) || bytes.Equal(q1.pake, q2.pake) {
		t.Fatal("reused ephemeral state")
	}
	if _, e := a1.Offer(nil); e == nil {
		t.Fatal("duplicate offer")
	}
	for _, curve := range []string{"p256", "siec", "ed25519", ""} {
		if _, e := New(nil, 0, curve, pakekey.PurposeTransfer, "room"); e == nil {
			t.Fatal("accepted unsupported curve")
		}
	}
}
func TestIndependentScheduleVectorAndSecretInfluence(t *testing.T) {
	data, e := os.ReadFile("testdata/schedule.json")
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]string
	if e = json.Unmarshal(data, &v); e != nil {
		t.Fatal(e)
	}
	decode := func(s string) []byte {
		b, e := hex.DecodeString(v[s])
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	p, k, salt, offer, response := decode("pakeSecret"), decode("kemSecret"), decode("salt"), decode("offer"), decode("response")
	got, e := Derive(p, k, v["purpose"], v["room"], offer, response, salt)
	if e != nil {
		t.Fatal(e)
	}
	for i, name := range []string{"key", "confirmationA", "confirmationB", "sasRoot", "sessionID"} {
		if !bytes.Equal(outputs(got)[i], decode(name)) {
			t.Fatalf("vector mismatch: %s", name)
		}
	}
	a, b, _ := Identities(v["purpose"], v["room"])
	if !bytes.Equal(a, decode("identityA")) || !bytes.Equal(b, decode("identityB")) {
		t.Fatal("identity vector")
	}
	for _, which := range []string{"pake", "kem", "purpose", "room", "offer", "response", "salt"} {
		pp, kk, ss, oo, rr := bytes.Clone(p), bytes.Clone(k), bytes.Clone(salt), bytes.Clone(offer), bytes.Clone(response)
		purpose, room := v["purpose"], v["room"]
		switch which {
		case "pake":
			pp[0] ^= 1
		case "kem":
			kk[0] ^= 1
		case "purpose":
			purpose = pakekey.PurposeSSH
		case "room":
			room += "!"
		case "offer":
			oo[0] ^= 1
		case "response":
			rr[0] ^= 1
		case "salt":
			ss[0] ^= 1
		}
		changed, e := Derive(pp, kk, purpose, room, oo, rr, ss)
		if e != nil {
			t.Fatal(e)
		}
		for i, out := range outputs(changed) {
			if (which == "pake" || which == "kem" || which == "salt") && i == 4 {
				continue
			}
			if bytes.Equal(out, outputs(got)[i]) {
				t.Fatalf("%s does not affect output %d", which, i)
			}
		}
	}
}
func TestIndependentConcurrentHandshakes(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			a, b, tag := pending(t, pakekey.PurposeSSH)
			reply, e := b.Confirm(tag)
			if e != nil {
				t.Error(e)
				return
			}
			if _, e = a.Confirm(reply); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
}
func FuzzEnvelope(f *testing.F) {
	a, _ := New([]byte("pw"), 0, Curve, pakekey.PurposeTransfer, "room")
	o, _ := a.Offer(nil)
	a.Close()
	f.Add(o)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = parse(b, 0, nil); _, _ = parse(b, 1, nil) })
}
func FuzzHandshakeState(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3})
	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 32 {
			return
		}
		h, _ := New([]byte("pw"), 0, Curve, pakekey.PurposeTransfer, "room")
		defer h.Close()
		for _, op := range ops {
			switch op % 5 {
			case 0:
				_, _ = h.Offer(nil)
			case 1:
				_, _ = h.Exchange(ops, nil, nil)
			case 2:
				_, _ = h.Confirm(ops)
			case 3:
				_, _ = h.Keys()
			case 4:
				h.Close()
			}
		}
	})
}
func BenchmarkHandshake(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		a, _ := New([]byte("pw"), 0, Curve, pakekey.PurposeTransfer, "room")
		c, _ := New([]byte("pw"), 1, Curve, pakekey.PurposeTransfer, "room")
		o, _ := a.Offer(nil)
		r, _ := c.Exchange(o, nil, nil)
		ta, _ := a.Exchange(r, nil, nil)
		tb, _ := c.Confirm(ta)
		a.Confirm(tb)
		a.Keys()
		c.Keys()
		b.ReportMetric(float64(len(o)+len(r)+64), "wire-bytes")
	}
}

func TestNISTACVPKeyGeneration(t *testing.T) {
	data, e := os.ReadFile("testdata/mlkem-acvp.json")
	if e != nil {
		t.Fatal(e)
	}
	var v struct{ Keygen struct{ D, Z, EK string } }
	if e = json.Unmarshal(data, &v); e != nil {
		t.Fatal(e)
	}
	seed, _ := hex.DecodeString(v.Keygen.D + v.Keygen.Z)
	want, _ := hex.DecodeString(v.Keygen.EK)
	dk, e := mlkem.NewDecapsulationKey768(seed)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(dk.EncapsulationKey().Bytes(), want) {
		t.Fatal("NIST ACVP keyGen vector mismatch")
	}
}
