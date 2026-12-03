package message

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
)

// DecodeJSONObject rejects duplicate keys, case aliases of schema fields and
// noncanonical base64 before decoding an untrusted handshake object. Unknown
// fields retain normal transport compatibility and have no negotiation meaning.
func DecodeJSONObject(b []byte, out any) error {
	schema := map[string]bool{}
	typ := reflect.TypeOf(out).Elem()
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "" {
			name = f.Name
		}
		if name == "-" {
			continue
		}
		schema[name] = f.Type.Kind() == reflect.Slice && f.Type.Elem().Kind() == reflect.Uint8
	}
	d := json.NewDecoder(bytes.NewReader(b))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return errors.New("expected JSON object")
	}
	seen := map[string]bool{}
	for d.More() {
		t, e = d.Token()
		if e != nil {
			return e
		}
		name, ok := t.(string)
		if !ok || seen[name] {
			return errors.New("duplicate JSON field")
		}
		seen[name] = true
		for canonical := range schema {
			if name != canonical && strings.EqualFold(name, canonical) {
				return errors.New("noncanonical JSON field name")
			}
		}
		var raw json.RawMessage
		if e = d.Decode(&raw); e != nil {
			return e
		}
		if schema[name] && !bytes.Equal(raw, []byte("null")) {
			var encoded string
			if e = json.Unmarshal(raw, &encoded); e != nil {
				return e
			}
			decoded, e := base64.StdEncoding.Strict().DecodeString(encoded)
			if e != nil {
				return e
			}
			if base64.StdEncoding.EncodeToString(decoded) != encoded {
				return errors.New("noncanonical handshake base64")
			}
		}
	}
	if _, e = d.Token(); e != nil {
		return e
	}
	if _, e = d.Token(); e != io.EOF {
		return errors.New("trailing JSON data")
	}
	return json.Unmarshal(b, out)
}
