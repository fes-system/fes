package gfx

import (
	"math/rand"
	"strings"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// fitOneByOne is what FitFace must give, found the slow way.
func fitOneByOne(face font.Face, text string, maxWidth int) string {
	if font.MeasureString(face, text).Ceil() <= maxWidth {
		return text
	}
	runes := []rune(text)
	for len(runes) > 1 {
		runes = runes[:len(runes)-1]
		if cut := string(runes) + "..."; font.MeasureString(face, cut).Ceil() <= maxWidth {
			return cut
		}
	}
	return string(runes)
}

func TestFitFaceKeepsAllThatFits(t *testing.T) {
	letters := []rune("AVToyWa. ,:/iIlm-é·▶▲")
	rnd := rand.New(rand.NewSource(1))
	uiMu.Lock()
	defer uiMu.Unlock()
	for range 4000 {
		var b strings.Builder
		for range 1 + rnd.Intn(40) {
			b.WriteRune(letters[rnd.Intn(len(letters))])
		}
		w := []Weight{WeightRegular, WeightBold, WeightTerminal, WeightPixel}[rnd.Intn(4)]
		face, width := uiFaceLocked(8+rnd.Intn(20), w), 1+rnd.Intn(300)
		if got, want := FitFace(face, b.String(), width), fitOneByOne(face, b.String(), width); got != want {
			t.Fatalf("%q in %d px of %v: %q, want %q", b.String(), width, w, got, want)
		}
	}
}

// countingFace counts the characters read.
type countingFace struct {
	font.Face
	read int
}

func (f *countingFace) GlyphAdvance(r rune) (advance fixed.Int26_6, ok bool) {
	f.read++
	return f.Face.GlyphAdvance(r)
}

// A failed room's page wraps a report of some thousand characters on every
// frame, and cuts its last line.
func TestWrapTextReadsLongTextFewTimes(t *testing.T) {
	uiMu.Lock()
	defer uiMu.Unlock()
	text := strings.Repeat("script run 22.8ms: thread cpu 22.61ms, 0 major/409 minor faults; ", 40)
	face := &countingFace{Face: uiFaceLocked(16, WeightRegular)}
	if lines := wrapText(face, text, 720, 8); len(lines) != 8 || !strings.HasSuffix(lines[7], "...") {
		t.Fatalf("lines %q", lines)
	}
	if most := 60 * len(text); face.read > most {
		t.Fatalf("wrapping %d characters read %d, want at most %d", len(text), face.read, most)
	} else {
		t.Logf("%d characters, %d read", len(text), face.read)
	}
}
