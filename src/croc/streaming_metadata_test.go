package croc

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestStreamingFileInfoWire(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		info := FileInfo{Name: "stdin", Streaming: streaming}
		// Both legacy and batched manifests use this sanitization path.
		payload, err := json.Marshal(fileInfoForWire(info))
		if err != nil {
			t.Fatal(err)
		}
		if present := bytes.Contains(payload, []byte(`"st":true`)); present != streaming {
			t.Fatalf("Streaming=%v: wire = %s", streaming, payload)
		}
		if !streaming && bytes.Contains(payload, []byte(`"st"`)) {
			t.Fatalf("ordinary file gained a streaming field: %s", payload)
		}
		var decoded FileInfo
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Streaming != streaming {
			t.Fatalf("Streaming round trip = %v; want %v", decoded.Streaming, streaming)
		}
	}
	var legacy FileInfo
	if err := json.Unmarshal([]byte(`{"n":"old-peer.txt","s":12,"c":false}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Streaming {
		t.Fatal("legacy metadata was interpreted as streaming")
	}
}
