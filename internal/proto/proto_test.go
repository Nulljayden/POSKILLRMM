package proto

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	frames := []struct {
		typ  int
		data []byte
	}{{FrameText, []byte(`{"resize":[80,24]}`)}, {FrameBinary, bytes.Repeat([]byte{0xAB}, 70000)}, {FrameBinary, []byte{}}}
	for _, f := range frames {
		if err := WriteRawFrame(&buf, f.typ, f.data); err != nil {
			t.Fatal(err)
		}
	}
	for i, f := range frames {
		typ, d, err := ReadRawFrame(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if typ != f.typ || !bytes.Equal(d, f.data) {
			t.Fatalf("frame %d mismatch", i)
		}
	}
}

func TestPolicyAllowed(t *testing.T) {
	p := &Policy{Features: map[string]bool{"terminal": true, "files": false}}
	if !p.Allowed("metrics") || !p.Allowed("terminal") || p.Allowed("files") || p.Allowed("ipmi") {
		t.Fatal("unexpected policy result")
	}
	var nilP *Policy
	if nilP.Allowed("terminal") || !nilP.Allowed("metrics") {
		t.Fatal("nil policy should only allow metrics")
	}
}
