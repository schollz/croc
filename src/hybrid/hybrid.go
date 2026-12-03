// Package hybrid implements croc's experimental version 3 peer handshake.
// See src/docs/HYBRID_HANDSHAKE.md. Instances belong to one control loop.
package hybrid

import (
	"bytes"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/schollz/croc/v11/src/pakekey"
	"github.com/schollz/pake/v3"
	"golang.org/x/crypto/hkdf"
)

const (
	Version     = 3
	Suite       = "croc-pake-p384-mlkem768-v1"
	Curve       = "p384"
	MaxPAKE     = 4096
	MaxEnvelope = 12288
)

var version = []byte{3, 0, 0, 0, 0, 0, 0, 0}
var errState = errors.New("unexpected hybrid handshake message or state")

func ValidateCurve(curve string) error {
	if curve != Curve {
		return fmt.Errorf("hybrid peer handshake requires --curve p384 (got %q); upgrade both croc clients", curve)
	}
	return nil
}
func Identities(purpose, room string) ([]byte, []byte, error) {
	if _, _, err := pakekey.Identities(purpose, room); err != nil {
		return nil, nil, err
	}
	fields := [][]byte{[]byte("croc/spake2/participant/v3"), version, []byte(purpose), []byte(room)}
	return frame(append(fields, []byte("receiver"))...), frame(append(fields, []byte("sender"))...), nil
}
func frame(fields ...[]byte) []byte {
	var b []byte
	for _, f := range fields {
		b = binary.LittleEndian.AppendUint64(b, uint64(len(f)))
		b = append(b, f...)
	}
	return b
}
func unframe(b []byte, maxFields int) ([][]byte, error) {
	var fields [][]byte
	for len(b) > 0 {
		if len(b) < 8 || len(fields) >= maxFields {
			return nil, errors.New("invalid hybrid framing")
		}
		n := binary.LittleEndian.Uint64(b)
		b = b[8:]
		if n > uint64(len(b)) {
			return nil, errors.New("truncated hybrid field")
		}
		fields = append(fields, b[:int(n)])
		b = b[int(n):]
	}
	return fields, nil
}
func featuresBytes(features []string) ([]byte, error) {
	if len(features) > 32 {
		return nil, errors.New("too many hybrid features")
	}
	sorted := slices.Clone(features)
	slices.Sort(sorted)
	var fields [][]byte
	for i, f := range sorted {
		if len(f) == 0 || len(f) > 128 || (i > 0 && f == sorted[i-1]) {
			return nil, errors.New("invalid hybrid feature")
		}
		for _, c := range []byte(f) {
			if c < 33 || c > 126 {
				return nil, errors.New("non-ASCII hybrid feature")
			}
		}
		fields = append(fields, []byte(f))
	}
	return frame(fields...), nil
}

// ValidatePAKE rejects duplicate/unknown JSON fields without reserializing the
// wire value. The pinned library remains responsible for roles and EC points.
func ValidatePAKE(b []byte) error {
	if len(b) == 0 || len(b) > MaxPAKE {
		return errors.New("invalid hybrid PAKE size")
	}
	allowed := map[string]bool{}
	for _, n := range []string{"Role", "Uᵤ", "Uᵥ", "Vᵤ", "Vᵥ", "Xᵤ", "Xᵥ", "Yᵤ", "Yᵥ", "P", "Pw", "Vpwᵤ", "Vpwᵥ", "Upwᵤ", "Upwᵥ", "Aα", "Aαᵤ", "Aαᵥ", "Zᵤ", "Zᵥ", "K"} {
		allowed[n] = true
	}
	d := json.NewDecoder(bytes.NewReader(b))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return errors.New("invalid hybrid PAKE object")
	}
	seen := map[string]bool{}
	for d.More() {
		t, e = d.Token()
		if e != nil {
			return e
		}
		name, ok := t.(string)
		if !ok || !allowed[name] || seen[name] {
			return errors.New("unknown or duplicate PAKE field")
		}
		seen[name] = true
		var value json.RawMessage
		if e = d.Decode(&value); e != nil {
			return e
		}
	}
	if _, e = d.Token(); e != nil {
		return e
	}
	if _, e = d.Token(); e != io.EOF {
		return errors.New("trailing PAKE JSON")
	}
	return nil
}

type envelope struct{ pake, kem, salt []byte }

func encode(role int, p, k, s []byte, features []string) ([]byte, error) {
	f, e := featuresBytes(features)
	if e != nil {
		return nil, e
	}
	b := frame([]byte("croc/hybrid/wire/v1"), version, []byte(Suite), []byte(Curve), []byte{byte(role)}, p, k, s, f)
	if len(b) > MaxEnvelope {
		return nil, errors.New("hybrid envelope too large")
	}
	return b, nil
}
func parse(b []byte, role int, features []string) (envelope, error) {
	if len(b) > MaxEnvelope {
		return envelope{}, errors.New("hybrid envelope too large")
	}
	f, e := unframe(b, 9)
	if e != nil {
		return envelope{}, e
	}
	if len(f) != 9 || !bytes.Equal(f[0], []byte("croc/hybrid/wire/v1")) || !bytes.Equal(f[1], version) || string(f[2]) != Suite || string(f[3]) != Curve || !bytes.Equal(f[4], []byte{byte(role)}) {
		return envelope{}, errors.New("unsupported hybrid version, suite, curve or role; upgrade both croc clients")
	}
	want, e := featuresBytes(features)
	if e != nil {
		return envelope{}, e
	}
	if !bytes.Equal(f[8], want) {
		return envelope{}, errors.New("hybrid features changed")
	}
	kemSize, saltSize := mlkem.EncapsulationKeySize768, 0
	if role == 1 {
		kemSize, saltSize = mlkem.CiphertextSize768, 32
	}
	if len(f[6]) != kemSize || len(f[7]) != saltSize {
		return envelope{}, errors.New("invalid hybrid KEM or salt size")
	}
	if e = ValidatePAKE(f[5]); e != nil {
		return envelope{}, e
	}
	var header struct{ Role *int }
	if e = json.Unmarshal(f[5], &header); e != nil || header.Role == nil || *header.Role != role {
		return envelope{}, errors.New("invalid hybrid PAKE role")
	}
	return envelope{f[5], f[6], f[7]}, nil
}

// Derive is the byte-exact, domain-separated two-secret schedule. It is exposed
// for independent vectors, never as an alternative to handshake confirmation.
func Derive(pakeSecret, kemSecret []byte, purpose, room string, offer, response, salt []byte) (pakekey.Keys, error) {
	if len(pakeSecret) != 32 || len(kemSecret) != 32 || len(salt) != 32 {
		return pakekey.Keys{}, errors.New("invalid hybrid secret or salt size")
	}
	a, b, e := Identities(purpose, room)
	if e != nil {
		return pakekey.Keys{}, e
	}
	t := frame([]byte("croc/hybrid/channel/v1"), version, []byte(Suite), []byte(purpose), []byte(room), []byte(Curve), a, b, offer, response)
	ikm := frame([]byte("croc/hybrid/secrets/v1"), pakeSecret, kemSecret)
	expand := func(label string) []byte {
		out := make([]byte, 32)
		_, err := io.ReadFull(hkdf.New(sha256.New, ikm, salt, frame([]byte("croc/hybrid/keys/v1"), []byte(label), t)), out)
		if err != nil {
			panic(err)
		}
		return out
	}
	tag := func(label string) []byte { m := hmac.New(sha256.New, expand(label)); m.Write(t); return m.Sum(nil) }
	sid := sha256.Sum256(t)
	return pakekey.Keys{EncryptionKey: expand("traffic"), ConfirmationA: tag("confirmation-a"), ConfirmationB: tag("confirmation-b"), SASRoot: expand("sas"), SessionID: sid[:]}, nil
}

// Handshake keeps ephemeral state and pending keys private until confirmation.
type Handshake struct {
	role          int
	stage         int // 0=new, 1=offer sent, 2=await confirmation, 3=complete, -1=closed
	purpose, room string
	p             *pake.Pake
	dk            *mlkem.DecapsulationKey768
	offer         []byte
	keys          pakekey.Keys
}

func New(password []byte, role int, curve, purpose, room string) (*Handshake, error) {
	if e := ValidateCurve(curve); e != nil {
		return nil, e
	}
	if role != 0 && role != 1 {
		return nil, errState
	}
	a, b, e := Identities(purpose, room)
	if e != nil {
		return nil, e
	}
	p, e := pake.InitCurveWithIdentities(password, role, Curve, a, b)
	if e != nil {
		return nil, e
	}
	return &Handshake{role: role, purpose: purpose, room: room, p: p}, nil
}
func (h *Handshake) Close() {
	h.p = nil
	h.dk = nil
	h.offer = nil
	h.keys = pakekey.Keys{}
	h.stage = -1
}
func (h *Handshake) Offer(features []string) (out []byte, err error) {
	defer func() {
		if err != nil {
			h.Close()
		}
	}()
	if h.role != 0 || h.stage != 0 {
		return nil, errState
	}
	h.dk, err = mlkem.GenerateKey768()
	if err != nil {
		return nil, err
	}
	h.offer, err = encode(0, h.p.Bytes(), h.dk.EncapsulationKey().Bytes(), nil, features)
	if err != nil {
		return nil, err
	}
	h.stage = 1
	return slices.Clone(h.offer), nil
}

// Exchange consumes the peer envelope. B returns its response; A returns its
// confirmation. No application material is returned.
func (h *Handshake) Exchange(peer []byte, peerFeatures, ourFeatures []string) (out []byte, err error) {
	defer func() {
		if err != nil {
			h.Close()
		}
	}()
	if (h.role == 0 && h.stage != 1) || (h.role == 1 && h.stage != 0) {
		return nil, errState
	}
	q, err := parse(peer, 1-h.role, peerFeatures)
	if err != nil {
		return nil, err
	}
	if err = h.p.Update(q.pake); err != nil {
		return nil, err
	}
	secret, err := h.p.SessionKey()
	if err != nil {
		return nil, err
	}
	var kemSecret, response, salt []byte
	if h.role == 1 {
		ek, e := mlkem.NewEncapsulationKey768(q.kem)
		if e != nil {
			return nil, e
		}
		var ciphertext []byte
		kemSecret, ciphertext = ek.Encapsulate()
		salt = make([]byte, 32)
		if _, err = rand.Read(salt); err != nil {
			return nil, err
		}
		response, err = encode(1, h.p.Bytes(), ciphertext, salt, ourFeatures)
		if err != nil {
			return nil, err
		}
		h.offer = slices.Clone(peer)
		out = response
	} else {
		kemSecret, err = h.dk.Decapsulate(q.kem)
		if err != nil {
			return nil, err
		}
		response = peer
		salt = q.salt
	}
	h.keys, err = Derive(secret, kemSecret, h.purpose, h.room, h.offer, response, salt)
	if err != nil {
		return nil, err
	}
	h.p = nil
	h.dk = nil
	h.offer = nil
	h.stage = 2
	if h.role == 0 {
		out = slices.Clone(h.keys.ConfirmationA)
	}
	return out, nil
}

// Confirm verifies the peer tag. B's reply must be sent successfully before
// the caller uses Keys. A receives no reply. Any failure permanently closes h.
func (h *Handshake) Confirm(tag []byte) ([]byte, error) {
	if h.stage != 2 {
		h.Close()
		return nil, errState
	}
	expected := h.keys.ConfirmationB
	if h.role == 1 {
		expected = h.keys.ConfirmationA
	}
	if !pakekey.Confirm(expected, tag) {
		h.Close()
		return nil, errors.New("hybrid peer confirmation failed")
	}
	h.stage = 3
	if h.role == 1 {
		return slices.Clone(h.keys.ConfirmationB), nil
	}
	return nil, nil
}
func (h *Handshake) Keys() (pakekey.Keys, error) {
	if h.stage != 3 {
		return pakekey.Keys{}, errState
	}
	keys := h.keys
	h.Close()
	return keys, nil
}
