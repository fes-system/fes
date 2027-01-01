package dreamcast

import (
	"bytes"
	"testing"
)

func TestDiscAndFlashRegion(t *testing.T) {
	boot := make([]byte, 2048)
	copy(boot, "SEGA SEGAKATANA SEGA ENTERPRISES0000 GD-ROM1/1  U       ")
	raw := append(make([]byte, 16), boot...)
	if DiscAreas(boot) != "U" || DiscAreas(raw) != "U" || DiscAreas(boot[:0x34]) != "" || DiscAreas(make([]byte, 2352)) != "" {
		t.Fatal("wrong areas")
	}
	copy(boot[0x30:], "JUE     ")
	if got := DiscAreas(boot); got != "JUE" {
		t.Fatal(got)
	}
	for text, want := range map[string]int{
		"SEGA SEGAKATANA  KABUTO Ver.1.01d": BIOSKnown, "SEGA SEGAKATANA  KABUTO Ver.1.004": BIOSJapanOnly, "SEGA": BIOSUnknown} {
		bios := make([]byte, BIOSSize)
		copy(bios[biosTitle:], text)
		if got := BIOSRank(bios); got != want {
			t.Fatalf("%q = %d", text, got)
		}
	}
	dump := func(first, second string) []byte {
		flash := bytes.Repeat([]byte{0xff}, FlashSize)
		copy(flash[0x1a000:], first)
		copy(flash[0x1a0a0:], second)
		return flash
	}
	for _, c := range []struct {
		flash, second, areas, want string
	}{
		{"00111Dreamcast  ", "00211Dreamcast  ", "J", "00011Dreamcast  "},
		{"00111Dreamcast  ", "00211Dreamcast  ", "U", "00111Dreamcast  "},
		{"00010Dreamcast  ", "00010Dreamcast  ", "E", "00210Dreamcast  "},
		{"00211Dreamcast  ", "00211Dreamcast  ", "JUE", "00211Dreamcast  "}, // its own fits
		{"00010Dreamcast  ", "00010Dreamcast  ", "UE", "00110Dreamcast  "},
		{"00010Dreamcast  ", "00010Dreamcast  ", "", "00010Dreamcast  "},
		{"", "", "U", "00110Dreamcast  "}, // erased
		{"", "", "J", "00000Dreamcast  "},
	} {
		flash := dump(c.flash, c.second)
		setFlashRegion(flash, c.areas)
		if got, again := string(flash[0x1a000:0x1a010]), string(flash[0x1a0a0+2]); got != c.want || again != c.want[2:3] {
			t.Errorf("%q for %q = %q, %q", c.flash, c.areas, got, again)
		}
		if !IsFlash(flash) {
			t.Error("no record")
		}
	}
}
