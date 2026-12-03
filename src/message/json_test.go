package message

import (
	"github.com/schollz/croc/v11/src/compress"
	"testing"
)

func TestRejectAmbiguousHandshakeJSON(t *testing.T) {
	for _, wire := range []string{`{"t":"pake","v":3,"v":3}`, `{"t":"pake","v":3,"V":3}`, `{"t":"pake","b":"AB=="}`, `{"t":"pake","b":"AA==\n"}`, `{"t":"pake","v":3,"\u0076":2}`, `{"t":"pake","b":"AA==","b":"AQ=="}`, `{"t":"pake","f":[],"f":[]}`} {
		if _, e := Decode(nil, compress.Compress([]byte(wire))); e == nil {
			t.Fatalf("ambiguous handshake accepted: %s", wire)
		}
	}
}
