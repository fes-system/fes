package corecatalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMediaProfileFirmwareFileValidatesAndRoundTrips(t *testing.T) {
	m := MediaProfileV2{FirmwareFile: "a 16 KiB 48K ROM"}
	if err := validateMediaProfileV2(m); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil || !strings.Contains(string(data), `"firmware_file":"a 16 KiB 48K ROM"`) {
		t.Fatalf("marshal %s %v", data, err)
	}
	var back MediaProfileV2
	if err := json.Unmarshal(data, &back); err != nil || back.FirmwareFile != m.FirmwareFile {
		t.Fatalf("round trip %+v %v", back, err)
	}
	if data, _ := json.Marshal(MediaProfileV2{}); strings.Contains(string(data), "firmware_file") {
		t.Fatalf("empty firmware_file emitted: %s", data)
	}
	for _, bad := range []string{"two\nlines", strings.Repeat("x", 161)} {
		if err := validateMediaProfileV2(MediaProfileV2{FirmwareFile: bad}); err == nil {
			t.Fatalf("accepted firmware_file %q", bad)
		}
	}
}
