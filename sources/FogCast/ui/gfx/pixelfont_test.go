package gfx

import "testing"

func TestPixelFacesDrawHardEdges(t *testing.T) {
	for _, w := range []Weight{WeightPixel, WeightTerminal} {
		m, _, width := UIText("FES Home 1999", PixelGrid(w)*2, w, 0)
		if m == nil || width < 1 {
			t.Fatalf("%s: no ink", w)
		}
		for _, a := range m.Pix {
			if a != 0 && a != 255 {
				t.Fatalf("%s: coverage %d is not ink or none", w, a)
			}
		}
	}
	m, _, _ := UIText("FES Home 1999", 16, WeightRegular, 0)
	soft := false
	for _, a := range m.Pix {
		soft = soft || (a != 0 && a != 255)
	}
	if !soft {
		t.Fatal("Regular lost its anti-aliasing")
	}
}

func TestPixelFaceFallsBackForMissingRunes(t *testing.T) {
	// VT323 has no Cyrillic; Go Regular does.
	m, _, _ := UIText("Ж", 32, WeightTerminal, 0)
	if m == nil {
		t.Fatal("no ink for a rune the pixel face lacks")
	}
	soft := false
	for _, a := range m.Pix {
		soft = soft || (a != 0 && a != 255)
	}
	if !soft {
		t.Fatal("fallback rune should draw in the anti-aliased Regular face")
	}
}

func TestPixelFaceAtGridMultipleIsWholePixels(t *testing.T) {
	// Press Start 2P is an 8-pixel design: at 16 px every design pixel is
	// 2x2, so every ink run along a row has even length.
	m, _, _ := UIText("A", 16, WeightPixel, 0)
	for y := 0; y < m.H; y++ {
		run := 0
		for x := 0; x <= m.W; x++ {
			if x < m.W && m.Pix[y*m.W+x] == 255 {
				run++
				continue
			}
			if run%2 != 0 {
				t.Fatalf("row %d has an odd ink run %d", y, run)
			}
			run = 0
		}
	}
}

func TestParseWeight(t *testing.T) {
	for _, w := range []Weight{WeightRegular, WeightBold, WeightPixel, WeightTerminal} {
		got, ok := ParseWeight(w.String())
		if !ok || got != w {
			t.Fatalf("ParseWeight(%q) = %v, %v", w.String(), got, ok)
		}
	}
	if _, ok := ParseWeight("italic"); ok {
		t.Fatal("italic is not a face")
	}
	if NormalizeWeight(9) != WeightRegular {
		t.Fatal("unknown weight should be Regular")
	}
}
