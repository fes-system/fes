package edid

import (
	"encoding/hex"
	"errors"
	"testing"
)

// captureDevice is what an HDMI capture device gave a DE25: 720p50 is a CEA
// code, while 720p60 is only a detailed timing.
const captureDevice = "00ffffffffffff00215730211d8d340133200103803c2278022895a7554ea3260f505421080081808140614001000100010001000100023a801871382d40582c4500c48e2100001e011d007251d01e206e28550055502100001e000000fc0048444d4920544f205553420a20000000fd0018551e641e000a20202020202001af02032ff14d1f222120133e3d3c05145f643f23090707830100006e030c000000003c20008001020304e50e616066656a5e00a0a0a0295030202500b0133200001819640080a3a02c50b0103510b01332000018000000000000000000000000000000000000000000000000000000000000000000000000000000000000000016"

func captured(t *testing.T) []byte {
	t.Helper()
	raw, err := hex.DecodeString(captureDevice)
	if err != nil || len(raw) != 256 {
		t.Fatalf("fixture: %d bytes, %v", len(raw), err)
	}
	return raw
}

func fixChecksums(raw []byte) {
	for block := 0; block+128 <= len(raw); block += 128 {
		var sum byte
		for _, b := range raw[block : block+127] {
			sum += b
		}
		raw[block+127] = -sum
	}
}

func TestSupports720pReadsCodesAndDetailedTimings(t *testing.T) {
	const no50, no60 = 1, 2
	for _, tc := range []struct {
		name           string
		remove         int
		want50, want60 bool
	}{
		{"as captured", 0, true, true},
		{"no VIC 19", no50, false, true},
		{"no 720p60 timing", no60, true, false},
	} {
		raw := captured(t)
		if tc.remove == no50 {
			for i := 133; i < 146; i++ {
				if raw[i] == 19 {
					raw[i] = 16
				}
			}
		}
		if tc.remove == no60 {
			raw[72+17] |= 0x80 // interlaced is not 720p
		}
		fixChecksums(raw)
		e, err := Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if e.SupportsVIC(4) || e.MonitorName != "HDMI TO USB" {
			t.Fatalf("%s: unexpected fixture %+v", tc.name, e)
		}
		if e.Supports720p(50) != tc.want50 || e.Supports720p(60) != tc.want60 || e.Supports720p(70) {
			t.Fatalf("%s: 50=%v 60=%v 70=%v", tc.name, e.Supports720p(50), e.Supports720p(60), e.Supports720p(70))
		}
	}
	var none *EDID
	if none.Supports720p(60) {
		t.Fatal("no EDID supports nothing")
	}
}

func TestSupports1080pReadsCodesAndDetailedTimings(t *testing.T) {
	// Capture device EDID lists VIC 16 (1080p60) and VIC 31 (1080p50) in the CEA block.
	raw := captured(t)
	e, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !e.Supports1080p(60) || !e.Supports1080p(50) || e.Supports1080p(75) {
		t.Fatalf("unexpected 1080p support: 60=%v 50=%v 75=%v", e.Supports1080p(60), e.Supports1080p(50), e.Supports1080p(75))
	}
	// Strip VIC 16 (0x10) and VIC 31 (0x1f), leaving only DTD check (no 1080p DTD in fixture).
	for i := 133; i < 146; i++ {
		if raw[i] == 16 || raw[i] == 31 {
			raw[i] = 4
		}
	}
	fixChecksums(raw)
	e2, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse stripped: %v", err)
	}
	if !e2.Supports1080p(60) || e2.Supports1080p(50) {
		t.Fatalf("expected stripped EDID to keep 1080p60 DTD and drop VIC 31: 60=%v 50=%v", e2.Supports1080p(60), e2.Supports1080p(50))
	}
	// Mark the 1080p60 DTD interlaced too -> both 60 and 50 must be false.
	raw[54+17] |= 0x80
	fixChecksums(raw)
	e3, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse interlaced: %v", err)
	}
	if e3.Supports1080p(60) || e3.Supports1080p(50) {
		t.Fatalf("expected interlaced DTD + no VIC to drop both: 60=%v 50=%v", e3.Supports1080p(60), e3.Supports1080p(50))
	}
	var none *EDID
	if none.Supports1080p(60) || none.Supports1080p(50) {
		t.Fatal("nil EDID must report false for 1080p")
	}
}

func TestParseRejectsMalformedInputs(t *testing.T) {
	change := func(at int, fix bool) []byte {
		raw := captured(t)
		raw[at] ^= 0x01
		if fix {
			fixChecksums(raw)
		}
		return raw
	}
	for name, raw := range map[string][]byte{
		"short":                   captured(t)[:64],
		"extension missing":       captured(t)[:128],
		"header":                  change(1, true),
		"base checksum":           change(20, false),
		"extension checksum":      change(135, false),
		"more blocks than read":   func() []byte { r := captured(t); r[126] = 3; fixChecksums(r); return r }(),
		"all zero, no EDID given": make([]byte, 256),
	} {
		if _, err := Parse(raw); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
