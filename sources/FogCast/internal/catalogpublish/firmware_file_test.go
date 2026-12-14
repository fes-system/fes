package catalogpublish

import "testing"

func TestNormalizeMediaProfileCarriesFirmwareFile(t *testing.T) {
	got := normalizeMediaProfile(MediaProfileSpec{FirmwareFile: "  a 192 KiB TOS image "})
	if got.FirmwareFile != "a 192 KiB TOS image" {
		t.Fatalf("firmware_file = %q", got.FirmwareFile)
	}
}
