package gfx

import (
	"bytes"
	"image"
	"image/color"
	"strings"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
)

func TestScalePxMatchesFormerDebugGlyphHeight(t *testing.T) {
	t.Parallel()
	if ScalePx(0) != GlyphPx || ScalePx(1) != 8 || ScalePx(2) != 16 || ScalePx(8) != 64 {
		t.Fatalf("ScalePx 0,1,2,8 = %d,%d,%d,%d", ScalePx(0), ScalePx(1), ScalePx(2), ScalePx(8))
	}
}

func TestSoftwareDrawTextWritesInk(t *testing.T) {
	t.Parallel()
	s, err := NewSoftware(64, 32)
	if err != nil {
		t.Fatal(err)
	}
	s.Clear(RGB(0, 0, 0))
	s.DrawText(0, 0, "A", 16, RGB(236, 240, 248))
	snap := s.Snapshot()
	if !snapshotHasInk(snap) {
		t.Fatal("expected UI-face ink")
	}
}

func TestSoftwareDrawTextTintsWithColor(t *testing.T) {
	t.Parallel()
	red := drawLetter("H", RGB(255, 0, 0))
	blue := drawLetter("H", RGB(0, 0, 255))
	if !snapshotHasNear(red, color.RGBA{255, 0, 0, 255}) {
		t.Fatal("red glyph missing red ink")
	}
	if !snapshotHasNear(blue, color.RGBA{0, 0, 255, 255}) {
		t.Fatal("blue glyph missing blue ink")
	}
	if sameOpaquePixels(red, blue) {
		t.Fatal("theme colours did not tint glyphs")
	}
}

func TestSoftwareDrawTextWeightBoldDiffersFromRegular(t *testing.T) {
	t.Parallel()
	const w, h = 96, 32
	regular, err := NewSoftware(w, h)
	if err != nil {
		t.Fatal(err)
	}
	bold, err := NewSoftware(w, h)
	if err != nil {
		t.Fatal(err)
	}
	regular.Clear(RGB(16, 16, 24))
	bold.Clear(RGB(16, 16, 24))
	col := RGB(236, 240, 248)
	regular.DrawText(2, 2, "FOGCAST", 20, col)
	bold.DrawTextWeight(2, 2, "FOGCAST", 20, WeightBold, col)
	if sameOpaquePixels(regular.Snapshot(), bold.Snapshot()) {
		t.Fatal("bold raster matched regular at the same size")
	}
	if !snapshotHasInk(bold.Snapshot()) {
		t.Fatal("bold face produced no ink")
	}
	if MeasureTextWeight("FOGCAST", 20, WeightBold) < MeasureText("FOGCAST", 20) {
		t.Fatal("expected bold advance to be at least as wide as regular")
	}
	if FitTextWeight("Super Nintendo Entertainment System", 16, 40, WeightBold) == "Super Nintendo Entertainment System" {
		t.Fatal("bold FitText should still truncate")
	}
	if TextHeightWeight(20, WeightBold) < 1 {
		t.Fatal("bold line height")
	}
}

func TestSoftwareDrawTextDiffersFromDebugText(t *testing.T) {
	t.Parallel()
	const w, h = 80, 24
	ui, err := NewSoftware(w, h)
	if err != nil {
		t.Fatal(err)
	}
	debug, err := NewSoftware(w, h)
	if err != nil {
		t.Fatal(err)
	}
	ui.Clear(RGB(16, 16, 24))
	debug.Clear(RGB(16, 16, 24))
	ui.DrawText(0, 0, "FOGCAST", 16, RGB(236, 240, 248))
	debug.DebugText(0, 0, "FOGCAST", 2)
	if sameOpaquePixels(ui.Snapshot(), debug.Snapshot()) {
		t.Fatal("DrawText matched DebugText 8x8 HUD")
	}
}

func TestWrapTextWrapsAndTruncates(t *testing.T) {
	t.Parallel()
	const size = 16
	if WrapText("", size, 80, 3) != nil {
		t.Fatal("empty")
	}
	if got := WrapText("Sonic", size, 400, 3); len(got) != 1 || got[0] != "Sonic" {
		t.Fatalf("short = %#v", got)
	}
	long := "A blue hedgehog dashes through Green Hill Zone collecting rings and leaping loops."
	lines := WrapText(long, size, 120, 8)
	if len(lines) < 2 {
		t.Fatalf("expected wrap, got %#v", lines)
	}
	for _, line := range lines {
		if MeasureText(line, size) > 120 {
			t.Fatalf("line overflows: %q width %d", line, MeasureText(line, size))
		}
	}
	capped := WrapText(long, size, 120, 2)
	if len(capped) != 2 {
		t.Fatalf("capped = %#v", capped)
	}
	if !strings.HasSuffix(capped[1], "...") {
		t.Fatalf("last line should ellipsize: %#v", capped)
	}
	if MeasureText(capped[1], size) > 120 {
		t.Fatalf("ellipsis overflows: %q", capped[1])
	}
	joined := strings.Join(capped, " ")
	if !strings.Contains(joined, "hedgehog") {
		t.Fatalf("lost leading copy: %#v", capped)
	}
}

func TestFitTextTruncatesWithEllipsis(t *testing.T) {
	t.Parallel()
	const size = 16
	long := "Super Nintendo Entertainment System"
	full := MeasureText(long, size)
	if full < 80 {
		t.Fatalf("expected a wide string, got %d", full)
	}
	got := FitText(long, size, 40)
	if got == long || !strings.HasSuffix(got, "...") {
		t.Fatalf("truncated %q", got)
	}
	if MeasureText(got, size) > 40 {
		t.Fatalf("ellipsis still overflows: %q width %d", got, MeasureText(got, size))
	}
	if FitText("OK", size, 400) != "OK" {
		t.Fatal("short string must stay intact")
	}
	if FitText("", size, 10) != "" {
		t.Fatal("empty")
	}
}

func TestUITextHasInkAndRespectsMaxWidth(t *testing.T) {
	t.Parallel()
	m, src, _ := UIText("TITLE", 16, WeightRegular, 0)
	if m == nil || src != m.Bounds() || !maskHasInk(m) {
		t.Fatalf("TITLE mask %v %v", m, src)
	}
	clipped, src, width := UIText("TITLE THAT WILL NOT FIT IN A NARROW CELL", 16, WeightRegular, 32)
	if clipped == nil || src.Dx() > 32 || src.Min != (image.Point{}) || width > 32 || width < src.Dx() {
		t.Fatalf("clipped part = %v, width %d", src, width)
	}
	// A trailing space widens the box alignment measures, not the ink.
	spaced, spacedSrc, spacedWidth := UIText("TITLE ", 16, WeightRegular, 0)
	plain, _, plainWidth := UIText("TITLE", 16, WeightRegular, 0)
	if spacedSrc != spaced.Bounds() || spacedWidth <= plainWidth || plainWidth < plain.W {
		t.Fatalf("widths %d and %d for ink %d", spacedWidth, plainWidth, plain.W)
	}
	if m, _, _ := UIText("", 16, WeightRegular, 0); m != nil {
		t.Fatal("empty text")
	}
	if m, _, _ := UIText("   ", 16, WeightRegular, 0); m != nil {
		t.Fatal("spaces have no ink")
	}
	again, _, _ := UIText("TITLE", 16, WeightRegular, 0)
	if again != m {
		t.Fatal("the same string laid out twice: its mask is not cached")
	}
}

// TestLayoutTextMatchesTheDrawer checks the glyph-cache composition against
// font.Drawer drawing the whole string from the same integer pen: within
// one coverage step, where overlapping glyphs round differently.
func TestLayoutTextMatchesTheDrawer(t *testing.T) {
	t.Parallel()
	for _, w := range []Weight{WeightRegular, WeightBold} {
		for _, size := range []int{12, 16, 24, 40} {
			for _, text := range []string{"Super Mario World", "AV Wolf Tay", "fi ffl ij", "Éclair · 1/2"} {
				uiMu.Lock()
				face := uiFaceLocked(size, w)
				line := LayoutText(face, text)
				adv := font.MeasureString(face, text)
				want := image.NewAlpha(image.Rect(-8, -size*2, adv.Ceil()+8, size))
				d := font.Drawer{Dst: want, Src: image.Opaque, Face: face}
				d.DrawString(text)
				uiMu.Unlock()
				if line.Advance != adv.Round() {
					t.Fatalf("%q %d: advance %d, want %d", text, size, line.Advance, adv.Round())
				}
				ink := line.Mask.Bounds().Add(line.Origin)
				for y := want.Rect.Min.Y; y < want.Rect.Max.Y; y++ {
					for x := want.Rect.Min.X; x < want.Rect.Max.X; x++ {
						got := 0
						if image.Pt(x, y).In(ink) {
							got = int(line.Mask.Pix[(y-ink.Min.Y)*line.Mask.W+x-ink.Min.X])
						}
						if diff := got - int(want.AlphaAt(x, y).A); diff < -1 || diff > 1 {
							t.Fatalf("%q %d %v: coverage at %d,%d = %d, drawer %d", text, size, w, x, y, got, want.AlphaAt(x, y).A)
						}
					}
				}
			}
		}
	}
}

func TestLayoutTextCopiesStridedGlyphsAndBlendsOverlap(t *testing.T) {
	// Each glyph is two rows in a wider atlas. B starts one pixel
	// before A ends. The face is free to reuse its storage after Glyph.
	atlas := image.NewAlpha(image.Rect(0, 0, 7, 4))
	copy(atlas.Pix[0:], []byte{10, 20, 100})
	copy(atlas.Pix[7:], []byte{30, 40, 200})
	copy(atlas.Pix[14:], []byte{150, 50, 60})
	copy(atlas.Pix[21:], []byte{250, 70, 80})
	face := &basicfont.Face{
		Advance: 2, Width: 3, Height: 2, Ascent: 2, Mask: atlas,
		Ranges: []basicfont.Range{{Low: 'A', High: 'C'}},
	}
	line := LayoutText(face, "AB")
	want := []byte{10, 20, 191, 50, 60, 30, 40, 253, 70, 80}
	if line.Mask == nil || !bytes.Equal(line.Mask.Pix, want) {
		t.Fatalf("overlapping glyphs = %+v, want %v", line.Mask, want)
	}
	clear(atlas.Pix)
	if again := LayoutText(face, "BA"); again.Mask == nil || !bytes.Equal(again.Mask.Pix, []byte{150, 50, 67, 20, 100, 250, 70, 100, 40, 200}) {
		t.Fatalf("glyphs retained atlas storage: %+v", again.Mask)
	}
}

func maskHasInk(m *Mask) bool {
	for _, v := range m.Pix {
		if v != 0 {
			return true
		}
	}
	return false
}

func TestFPGADrawTextRecordsAndReplays(t *testing.T) {
	t.Parallel()
	f, err := NewFPGA(64, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.BeginFrame()
	f.Clear(RGB(8, 8, 12))
	f.DrawText(2, 2, "KIT", 16, RGB(255, 0, 170))
	f.Present()
	var saw bool
	for _, c := range f.Commands() {
		if c.Op == OpDrawText && c.Text == "KIT" && c.SizePx == 16 && c.Color == RGB(255, 0, 170) && c.Weight == WeightRegular {
			saw = true
		}
		if c.Op == OpDebugText {
			t.Fatal("DrawText must not record OpDebugText")
		}
	}
	if !saw {
		t.Fatalf("missing OpDrawText in %v", f.Commands())
	}
	raw, err := f.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	sw, err := NewSoftware(64, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayBytes(sw, raw); err != nil {
		t.Fatal(err)
	}
	if !sameOpaquePixels(f.Snapshot(), sw.Snapshot()) {
		t.Fatal("replay pixels differ from FPGA software raster")
	}
}

// The stream carries the drawn part of a mask, so a replay draws it alone.
func TestFPGADrawMaskRecordsAndReplays(t *testing.T) {
	t.Parallel()
	f, err := NewFPGA(64, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, all, _ := UIText("KIT", 16, WeightBold, 0)
	src := image.Rect(2, -3, all.Max.X-1, all.Max.Y)
	f.BeginFrame()
	f.Clear(RGB(8, 8, 12))
	f.DrawMask(m, src, -1, 4, RGBA(255, 0, 170, 200))
	f.Present()
	var drawn *Command
	for _, c := range f.Commands() {
		if c.Op == OpDrawMask {
			drawn = &c
		}
	}
	if drawn == nil || drawn.X != -1 || drawn.Y != 7 || drawn.Width != all.Max.X-3 || drawn.Height != all.Max.Y {
		t.Fatalf("recorded %+v", drawn)
	}
	raw, err := f.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	sw, err := NewSoftware(64, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayBytes(sw, raw); err != nil {
		t.Fatal(err)
	}
	if !sameOpaquePixels(f.Snapshot(), sw.Snapshot()) {
		t.Fatal("replay pixels differ from FPGA software raster")
	}
}

func TestFPGADrawTextWeightRecordsBold(t *testing.T) {
	t.Parallel()
	f, err := NewFPGA(64, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.BeginFrame()
	f.Clear(RGB(8, 8, 12))
	f.DrawTextWeight(2, 2, "KIT", 16, WeightBold, RGB(255, 0, 170))
	f.Present()
	var saw bool
	for _, c := range f.Commands() {
		if c.Op == OpDrawText && c.Text == "KIT" && c.Weight == WeightBold {
			saw = true
		}
	}
	if !saw {
		t.Fatalf("missing bold OpDrawText in %v", f.Commands())
	}
	raw, err := f.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	_, cmds, err := DecodeStream(raw)
	if err != nil {
		t.Fatal(err)
	}
	var decoded bool
	for _, c := range cmds {
		if c.Op == OpDrawText && c.Weight == WeightBold && c.Text == "KIT" {
			decoded = true
		}
	}
	if !decoded {
		t.Fatalf("decoded weight missing in %v", cmds)
	}
	sw, err := NewSoftware(64, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReplayBytes(sw, raw); err != nil {
		t.Fatal(err)
	}
	if !sameOpaquePixels(f.Snapshot(), sw.Snapshot()) {
		t.Fatal("bold replay pixels differ from FPGA software raster")
	}
}

func drawLetter(letter string, c Color) *image.RGBA {
	s, err := NewSoftware(32, 32)
	if err != nil {
		panic(err)
	}
	s.Clear(RGB(0, 0, 0))
	s.DrawText(2, 2, letter, 20, c)
	return s.Snapshot()
}

func snapshotHasInk(img *image.RGBA) bool {
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
			return true
		}
	}
	return false
}

func snapshotHasNear(img *image.RGBA, want color.RGBA) bool {
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			p := img.RGBAAt(x, y)
			if colorNear(p, want, 40) {
				return true
			}
		}
	}
	return false
}

func colorNear(p, want color.RGBA, slop int) bool {
	dr := abs8(int(p.R) - int(want.R))
	dg := abs8(int(p.G) - int(want.G))
	db := abs8(int(p.B) - int(want.B))
	return dr <= slop && dg <= slop && db <= slop && p.A > 128
}

func abs8(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func sameOpaquePixels(a, b *image.RGBA) bool {
	if a.Bounds() != b.Bounds() || len(a.Pix) != len(b.Pix) {
		return false
	}
	for i := 0; i < len(a.Pix); i += 4 {
		if a.Pix[i] != b.Pix[i] || a.Pix[i+1] != b.Pix[i+1] || a.Pix[i+2] != b.Pix[i+2] {
			return false
		}
	}
	return true
}

// TestDrawMaskIsTheExpandedBlend draws a clipped part of a mask and
// checks it against blending the equivalent straight-alpha RGBA texture.
func TestDrawMaskIsTheExpandedBlend(t *testing.T) {
	m := &Mask{W: 30, H: 17, Pix: make([]byte, 30*17)}
	for i := range m.Pix {
		m.Pix[i] = byte(i * 37)
	}
	src := image.Rect(2, 1, 24, 14)
	for _, c := range []Color{RGB(250, 20, 90), RGBA(10, 200, 160, 133), RGBA(1, 2, 3, 0)} {
		s, _ := NewSoftware(16, 14)
		s.Clear(RGBA(30, 70, 150, 120))
		want := s.Snapshot()
		scalarTextureDraw(want, ExpandMask(m, src, c), nil, Rect{X: -3, Y: 5, W: float32(src.Dx()), H: float32(src.Dy())})
		s.DrawMask(m, src, -3, 5, c)
		for i := range s.pix {
			if s.pix[i] != want.Pix[i] {
				t.Fatalf("%v: draw differs at byte %d", c, i)
			}
		}
		if got := testing.AllocsPerRun(10, func() { s.DrawMask(m, src, -3, 5, c) }); got != 0 {
			t.Fatalf("draw allocated %v times", got)
		}
	}
}

func TestMaskBlocksAndTailsMatchScalar(t *testing.T) {
	// Unaligned starts, stride padding, empty blocks, every possible
	// coverage and all tail lengths. Compare even the untouched bytes.
	const stride = 280 * 4
	mask := make([]byte, 275*4)
	for x := 0; x < 264; x++ {
		mask[275+1+x] = byte(x)
		mask[2*275+1+x] = 255
	}
	for _, c := range []Color{RGB(252, 1, 120), RGB(0, 255, 0), RGBA(37, 91, 225, 133)} {
		for _, width := range []int{1, 7, 8, 9, 15, 16, 17, 256, 257, 258, 259, 260, 261, 262, 263} {
			got := make([]byte, 5*stride)
			for i := range got {
				got[i] = byte(i * 71)
			}
			want := bytes.Clone(got)
			src, at := image.Rect(1, 1, 1+width, 4), image.Pt(3, 1)
			for y := 0; y < src.Dy(); y++ {
				for x := 0; x < width; x++ {
					v := mask[(y+src.Min.Y)*275+src.Min.X+x]
					blendOver(want, (y+at.Y)*stride+(x+at.X)*4, c.R, c.G, c.B, expandAlpha(c.A, v))
				}
			}
			expandRows(got, stride, mask, 275, src, at, c)
			if !bytes.Equal(got, want) {
				t.Fatalf("mask differs for width %d, colour %v", width, c)
			}
		}
	}
}
