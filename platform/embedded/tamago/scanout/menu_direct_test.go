// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"math/bits"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/embeddedcontrol"
	g "github.com/fes-system/fes/platform/embedded/tamago/embeddedcontrol/generated"
)

type fakeMenuIO struct {
	want       embeddedcontrol.Identity
	generation uint64
	sequence   uint32
	slot       uint32
	flags      uint32
	delayPolls int
	seqPolls   int
	writes     []uint32
}

func newFakeMenuIO(want embeddedcontrol.Identity, generation uint64) *fakeMenuIO {
	return &fakeMenuIO{want: want, generation: generation, flags: menuReady}
}

func (f *fakeMenuIO) Read32(offset uint32) (uint32, error) {
	switch offset {
	case 0:
		return g.FesEmbeddedMagic, nil
	case 4:
		return g.FesEmbeddedVersion, nil
	case 8:
		return f.want.ABI, nil
	case 12, 16, 20, 24:
		return f.want.Build[(offset-12)/4], nil
	case g.FesEmbeddedRegGenerationLo:
		return uint32(f.generation), nil
	case g.FesEmbeddedRegGenerationHi:
		return uint32(f.generation >> 32), nil
	case g.FesEmbeddedRegStatus:
		return g.FesEmbeddedStatusEnabled, nil
	case menuStatus:
		return f.flags, nil
	case menuResultLo:
		if f.flags&menuReady != 0 {
			return 0, nil
		}
		return uint32(f.generation), nil
	case menuResultLo + 4:
		if f.flags&menuReady != 0 {
			return 0, nil
		}
		return uint32(f.generation >> 32), nil
	case menuResultLo + 8:
		return f.sequence, nil
	case menuResultLo + 12:
		if f.seqPolls < f.delayPolls {
			f.seqPolls++
			if f.sequence > 0 {
				return f.sequence - 1, nil
			}
			return 0, nil
		}
		return f.sequence, nil
	case menuResultLo + 16:
		return 0, nil
	case menuResultLo + 20:
		return f.slot, nil
	case menuBase:
		return 0x95000000, nil
	case menuBase + 4:
		return uint32(MenuArenaBytes), nil
	case menuBase + 8:
		return 5120, nil
	case menuBase + 12:
		return 1280, nil
	case menuBase + 16:
		return 720, nil
	case menuBase + 20:
		return 0x31534d46, nil
	case menuBase + 24:
		return 1, nil
	default:
		return 0, fmtErrorf("unexpected Read32 %#x", offset)
	}
}

func fmtErrorf(format string, args ...any) error {
	return errors.New(format)
}

func (f *fakeMenuIO) Write32(offset, value uint32) error {
	if offset == menuSequence {
		f.sequence = value
	} else if offset == menuSlot {
		f.slot = value
	} else if offset == menuCommand {
		f.flags = menuRunning | menuSubmitReady
		f.seqPolls = 0
	}
	f.writes = append(f.writes, offset, value)
	return nil
}

type fakeBatchMenuIO struct {
	*fakeMenuIO
	batchCalls int
}

func (f *fakeBatchMenuIO) Write32Batch(offsets, values []uint32) error {
	if len(offsets) != len(values) {
		return errors.New("mismatched Write32Batch lengths")
	}
	f.batchCalls++
	for i, off := range offsets {
		if err := f.Write32(off, values[i]); err != nil {
			return err
		}
	}
	return nil
}

type directMenuMem struct {
	arena     []byte
	mirror    []byte
	written   [2]uint64
	publishes int
	writes    int
	directOK  bool
}

func newDirectMenuMem(directOK bool) *directMenuMem {
	return &directMenuMem{
		arena:    make([]byte, MenuArenaBytes),
		mirror:   make([]byte, MenuArenaBytes),
		directOK: directOK,
	}
}

func (m *directMenuMem) Size() uint64 { return MenuArenaBytes }
func (m *directMenuMem) Write(offset uint64, src []byte) error {
	m.writes++
	copy(m.arena[offset:offset+uint64(len(src))], src)
	copy(m.mirror[offset:offset+uint64(len(src))], src)
	return nil
}
func (m *directMenuMem) Publish() error { m.publishes++; return nil }

func (m *directMenuMem) DirectSlot(slot uint32) (uintptr, uintptr, uint64, bool) {
	if !m.directOK || slot > 1 {
		return 0, 0, 0, false
	}
	off := uintptr(slot) * uintptr(menuSlotBytes)
	return uintptr(unsafe.Pointer(&m.arena[off])), uintptr(unsafe.Pointer(&m.mirror[off])), menuSlotBytes, true
}

func (m *directMenuMem) RecordDirectWrite(slot uint32, n uint64) error {
	if slot > 1 || n == 0 || m.written[slot]+n > 1280*720*4 {
		return errors.New("invalid direct write record")
	}
	m.written[slot] += n
	return nil
}

type fakeDualConverter struct {
	frame       *image.RGBA
	mem         *directMenuMem
	dualCalls   int
	singleCalls int
	failAfter   int
}

func (c *fakeDualConverter) ConvertRGBAToXRGB(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, width, height int) error {
	c.singleCalls++
	if c.failAfter > 0 && c.singleCalls >= c.failAfter {
		return errors.New("injected single converter failure")
	}
	srcOffset := int(srcBase - uintptr(unsafe.Pointer(&c.frame.Pix[0])))
	arenaBase := uintptr(unsafe.Pointer(&c.mem.arena[0]))
	mirrorBase := uintptr(unsafe.Pointer(&c.mem.mirror[0]))
	var dstSlice []byte
	var dstOffset int
	if dstBase >= arenaBase && dstBase < arenaBase+uintptr(len(c.mem.arena)) {
		dstSlice = c.mem.arena
		dstOffset = int(dstBase - arenaBase)
	} else {
		dstSlice = c.mem.mirror
		dstOffset = int(dstBase - mirrorBase)
	}
	for y := 0; y < height; y++ {
		src := c.frame.Pix[srcOffset+y*srcStride:]
		dst := dstSlice[dstOffset+y*dstStride:]
		for x := 0; x < width*4; x += 4 {
			rgba := binary.LittleEndian.Uint32(src[x:])
			binary.LittleEndian.PutUint32(dst[x:], bits.ReverseBytes32(rgba)>>8|0xff000000)
		}
	}
	return nil
}

func (c *fakeDualConverter) ConvertRGBAToXRGBDual(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, mirrorBase uintptr, mirrorStride int, width, height int) error {
	c.dualCalls++
	if c.failAfter > 0 && c.dualCalls >= c.failAfter {
		return errors.New("injected dual converter failure")
	}
	srcOffset := int(srcBase - uintptr(unsafe.Pointer(&c.frame.Pix[0])))
	dstOffset := int(dstBase - uintptr(unsafe.Pointer(&c.mem.arena[0])))
	mirOffset := int(mirrorBase - uintptr(unsafe.Pointer(&c.mem.mirror[0])))
	for y := 0; y < height; y++ {
		src := c.frame.Pix[srcOffset+y*srcStride:]
		dst := c.mem.arena[dstOffset+y*dstStride:]
		mir := c.mem.mirror[mirOffset+y*mirrorStride:]
		for x := 0; x < width*4; x += 4 {
			rgba := binary.LittleEndian.Uint32(src[x:])
			xrgb := bits.ReverseBytes32(rgba)>>8 | 0xff000000
			binary.LittleEndian.PutUint32(dst[x:], xrgb)
			binary.LittleEndian.PutUint32(mir[x:], xrgb)
		}
	}
	return nil
}

type fakeSingleConverter struct {
	frame *image.RGBA
	mem   *directMenuMem
	calls int
}

func (c *fakeSingleConverter) ConvertRGBAToXRGB(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, width, height int) error {
	c.calls++
	srcOffset := int(srcBase - uintptr(unsafe.Pointer(&c.frame.Pix[0])))
	arenaBase := uintptr(unsafe.Pointer(&c.mem.arena[0]))
	mirrorBase := uintptr(unsafe.Pointer(&c.mem.mirror[0]))
	var dstSlice []byte
	var dstOffset int
	if dstBase >= arenaBase && dstBase < arenaBase+uintptr(len(c.mem.arena)) {
		dstSlice = c.mem.arena
		dstOffset = int(dstBase - arenaBase)
	} else {
		dstSlice = c.mem.mirror
		dstOffset = int(dstBase - mirrorBase)
	}
	for y := 0; y < height; y++ {
		src := c.frame.Pix[srcOffset+y*srcStride:]
		dst := dstSlice[dstOffset+y*dstStride:]
		for x := 0; x < width*4; x += 4 {
			rgba := binary.LittleEndian.Uint32(src[x:])
			binary.LittleEndian.PutUint32(dst[x:], bits.ReverseBytes32(rgba)>>8|0xff000000)
		}
	}
	return nil
}

func makeTestMenuFrame(seed byte) *image.RGBA {
	frame := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 0; y < 720; y += 19 {
		for x := 0; x < 1280; x += 31 {
			frame.SetRGBA(x, y, color.RGBA{R: seed + byte(x), G: seed ^ byte(y), B: byte(x + y), A: 0x44})
		}
	}
	return frame
}

func verifyXRGBSlot(t *testing.T, buf []byte, frame *image.RGBA) {
	t.Helper()
	for y := 0; y < 720; y += 19 {
		for x := 0; x < 1280; x += 31 {
			off := y*5120 + x*4
			px := frame.RGBAAt(x, y)
			want := []byte{px.B, px.G, px.R, 0xff}
			if !bytes.Equal(buf[off:off+4], want) {
				t.Fatalf("slot pixel (%d,%d)=%x want %x", x, y, buf[off:off+4], want)
			}
		}
	}
}

func TestMenuPresenterDirectDualAndSingleConverterPaths(t *testing.T) {
	want := embeddedcontrol.Identity{ABI: MenuControlABI, Build: [4]uint32{1, 2, 3, 4}}
	limits := MenuLimits{
		ReaderLimits:       ReaderLimits{Timeout: time.Second, MaxPolls: 16, Now: time.Now, Yield: func() {}},
		PublicationTimeout: 4 * time.Second,
	}

	// 1. DualRGBABandConverter writes slot 0 and slot 1 in single-pass bands.
	mem := newDirectMenuMem(true)
	conv := &fakeDualConverter{mem: mem}
	io := newFakeMenuIO(want, 1)
	m, err := NewMenuPresenter(context.Background(), MenuHooks{IO: io, Memory: mem, Owns: func() error { return nil }, BandConverter: conv}, want, 1, 0x95000000, limits)
	if err != nil {
		t.Fatal(err)
	}
	for slot := 0; slot < 2; slot++ {
		frame := makeTestMenuFrame(byte(slot*37 + 5))
		conv.frame = frame
		res, err := m.PresentFrame(context.Background(), frame)
		if err != nil {
			t.Fatalf("slot %d PresentFrame: %v", slot, err)
		}
		if res.Slot != uint32(slot) || res.Sequence != uint32(slot+1) {
			t.Fatalf("slot %d unexpected result: %+v", slot, res)
		}
		off := uintptr(slot) * uintptr(menuSlotBytes)
		verifyXRGBSlot(t, mem.arena[off:off+3686400], frame)
		verifyXRGBSlot(t, mem.mirror[off:off+3686400], frame)
		if mem.written[slot] != 3686400 {
			t.Fatalf("slot %d written=%d, want 3686400", slot, mem.written[slot])
		}
	}
	if bandRows := MenuDirectBandRows; bandRows != 360 {
		t.Fatalf("MenuDirectBandRows=%d, want 360", bandRows)
	}
	if mem.writes != 0 || conv.dualCalls != 4 || conv.singleCalls != 0 {
		t.Fatalf("unexpected direct dual counts: writes=%d dual=%d single=%d", mem.writes, conv.dualCalls, conv.singleCalls)
	}

	// 2. Single-target RGBABandConverter still updates both dst and mirror across 2 calls per band.
	mem2 := newDirectMenuMem(true)
	frame := makeTestMenuFrame(99)
	sconv := &fakeSingleConverter{frame: frame, mem: mem2}
	m2, err := NewMenuPresenter(context.Background(), MenuHooks{IO: newFakeMenuIO(want, 1), Memory: mem2, Owns: func() error { return nil }, BandConverter: sconv}, want, 1, 0x95000000, limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m2.PresentFrame(context.Background(), frame); err != nil {
		t.Fatal(err)
	}
	if mem2.writes != 0 || sconv.calls != 4 {
		t.Fatalf("unexpected single-converter counts: writes=%d calls=%d", mem2.writes, sconv.calls)
	}
	verifyXRGBSlot(t, mem2.arena[:3686400], frame)
	verifyXRGBSlot(t, mem2.mirror[:3686400], frame)

	// 2b. Write32Batch IO extension batches command CSR writes.
	memBatch := newDirectMenuMem(true)
	bconv := &fakeSingleConverter{frame: frame, mem: memBatch}
	bio := &fakeBatchMenuIO{fakeMenuIO: newFakeMenuIO(want, 1)}
	mb, err := NewMenuPresenter(context.Background(), MenuHooks{IO: bio, Memory: memBatch, Owns: func() error { return nil }, BandConverter: bconv}, want, 1, 0x95000000, limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mb.PresentFrame(context.Background(), frame); err != nil {
		t.Fatal(err)
	}
	if bio.batchCalls != 1 || len(bio.writes) != 10 {
		t.Fatalf("unexpected Write32Batch counts: batchCalls=%d writes=%d", bio.batchCalls, len(bio.writes))
	}

	// 3. DirectSlot returning ok=false falls back to scalar Surface.Present.
	mem3 := newDirectMenuMem(false)
	conv3 := &fakeDualConverter{frame: frame, mem: mem3}
	m3, err := NewMenuPresenter(context.Background(), MenuHooks{IO: newFakeMenuIO(want, 1), Memory: mem3, Owns: func() error { return nil }, BandConverter: conv3}, want, 1, 0x95000000, limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m3.PresentFrame(context.Background(), frame); err != nil {
		t.Fatal(err)
	}
	if mem3.writes == 0 || conv3.dualCalls != 0 {
		t.Fatalf("expected scalar fallback: writes=%d dualCalls=%d", mem3.writes, conv3.dualCalls)
	}
}

func TestMenuPresenterDirectOwnsAndConverterFailureRetires(t *testing.T) {
	want := embeddedcontrol.Identity{ABI: MenuControlABI, Build: [4]uint32{1, 2, 3, 4}}
	limits := MenuLimits{
		ReaderLimits:       ReaderLimits{Timeout: time.Second, MaxPolls: 16, Now: time.Now, Yield: func() {}},
		PublicationTimeout: 4 * time.Second,
	}

	// Mid-copy Owns() failure must retire before Publish or issuing command.
	frame := makeTestMenuFrame(11)
	mem := newDirectMenuMem(true)
	conv := &fakeDualConverter{frame: frame, mem: mem}
	m, err := NewMenuPresenter(context.Background(), MenuHooks{
		IO:            newFakeMenuIO(want, 1),
		Memory:        mem,
		BandConverter: conv,
		Owns: func() error {
			if conv.dualCalls == 1 {
				return errors.New("lost ownership mid-band")
			}
			return nil
		},
	}, want, 1, 0x95000000, limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.PresentFrame(context.Background(), frame); err == nil {
		t.Fatal("expected mid-copy ownership failure")
	} else if !m.retired || mem.publishes != 0 {
		t.Fatalf("expected presenter retired without publish: retired=%t publishes=%d err=%v", m.retired, mem.publishes, err)
	}
	if _, err := m.PresentFrame(context.Background(), frame); !errors.Is(err, ErrReaderRetired) {
		t.Fatalf("expected ErrReaderRetired after failure, got %v", err)
	}

	// Mid-copy converter error must also retire presenter without Publish.
	mem2 := newDirectMenuMem(true)
	conv2 := &fakeDualConverter{frame: frame, mem: mem2, failAfter: 2}
	m2, err := NewMenuPresenter(context.Background(), MenuHooks{
		IO:            newFakeMenuIO(want, 1),
		Memory:        mem2,
		BandConverter: conv2,
		Owns:          func() error { return nil },
	}, want, 1, 0x95000000, limits)
	if err != nil {
		t.Fatal(err)
	}
	var mf *MenuFailure
	if _, err := m2.PresentFrame(context.Background(), frame); !errors.As(err, &mf) || mf.Stage != "copy" || !m2.retired || mem2.publishes != 0 {
		t.Fatalf("expected retired MenuFailure at copy stage, got %v retired=%t publishes=%d", err, m2.retired, mem2.publishes)
	}
}

func TestMenuLimitsHighPollBudget(t *testing.T) {
	want := embeddedcontrol.Identity{ABI: MenuControlABI, Build: [4]uint32{1, 2, 3, 4}}
	limits := MenuLimits{
		ReaderLimits:       ReaderLimits{Timeout: time.Second, MaxPolls: 512, Now: time.Now, Yield: func() {}},
		PublicationTimeout: 4 * time.Second,
	}
	if err := limits.Validate(); err != nil {
		t.Fatalf("expected MaxPolls=512 to validate, got %v", err)
	}
	over := limits
	over.MaxPolls = 513
	if err := over.Validate(); !errors.Is(err, ErrReaderArgument) {
		t.Fatalf("expected MaxPolls=513 to fail with ErrReaderArgument, got %v", err)
	}

	frame := makeTestMenuFrame(19)
	io := newFakeMenuIO(want, 1)
	io.delayPolls = 80
	mem := newDirectMenuMem(true)
	conv := &fakeDualConverter{frame: frame, mem: mem}
	pollLimits := MenuLimits{
		ReaderLimits:       ReaderLimits{Timeout: time.Second, MaxPolls: 256, Now: time.Now, Yield: func() {}},
		PublicationTimeout: 4 * time.Second,
	}
	m, err := NewMenuPresenter(context.Background(), MenuHooks{IO: io, Memory: mem, BandConverter: conv, Owns: func() error { return nil }}, want, 1, 0x95000000, pollLimits)
	if err != nil {
		t.Fatal(err)
	}
	obs, err := m.PresentFrame(context.Background(), frame)
	if err != nil {
		t.Fatalf("expected PresentFrame to complete after 80 polls with MaxPolls=256, got %v", err)
	}
	if obs.Sequence != 1 || io.seqPolls != 80 {
		t.Fatalf("unexpected observation=%+v seqPolls=%d", obs, io.seqPolls)
	}
}

type fakeRWBatchMenuIO struct {
	*fakeBatchMenuIO
	readBatchLens []int
	corruptGenOn  int
}

func (f *fakeRWBatchMenuIO) SelfCheckedBatch() bool { return true }

func (f *fakeRWBatchMenuIO) Read32Batch(offsets, values []uint32) error {
	if len(offsets) != len(values) {
		return errors.New("mismatched Read32Batch lengths")
	}
	f.readBatchLens = append(f.readBatchLens, len(offsets))
	for i, off := range offsets {
		v, err := f.Read32(off)
		if err != nil {
			return err
		}
		values[i] = v
	}
	if f.corruptGenOn > 0 && len(f.readBatchLens) == f.corruptGenOn && len(offsets) == 20 {
		values[len(values)-3] ^= 1
	}
	return nil
}

func TestMenuPresenterCombinedRead32BatchPaths(t *testing.T) {
	want := embeddedcontrol.Identity{ABI: MenuControlABI, Build: [4]uint32{1, 2, 3, 4}}
	limits := MenuLimits{
		ReaderLimits:       ReaderLimits{Timeout: time.Second, MaxPolls: 16, Now: time.Now, Yield: func() {}},
		PublicationTimeout: 4 * time.Second,
	}
	frame := makeTestMenuFrame(23)
	mem := newDirectMenuMem(true)
	conv := &fakeDualConverter{frame: frame, mem: mem}
	io := &fakeRWBatchMenuIO{fakeBatchMenuIO: &fakeBatchMenuIO{fakeMenuIO: newFakeMenuIO(want, 1)}}
	ownsCalls := 0
	m, err := NewMenuPresenter(context.Background(), MenuHooks{
		IO: io, Memory: mem, BandConverter: conv,
		Owns: func() error { ownsCalls++; return nil },
	}, want, 1, 0x95000000, limits)
	if err != nil {
		t.Fatal(err)
	}
	// Frame 1 (m.started == false): owner(13), snapshotAndOwner(20).
	obs1, err := m.PresentFrame(context.Background(), frame)
	if err != nil || obs1.Sequence != 1 {
		t.Fatalf("frame 1 failed: obs=%+v err=%v", obs1, err)
	}
	// Frame 2 (m.started == true): initial owner(13), combined ownerAndSnapshot(20), completion snapshotAndOwner(20).
	io.readBatchLens = nil
	ownsCalls = 0
	obs2, err := m.PresentFrame(context.Background(), frame)
	if err != nil || obs2.Sequence != 2 {
		t.Fatalf("frame 2 failed: obs=%+v err=%v", obs2, err)
	}
	wantLens := []int{13, 20, 20}
	if len(io.readBatchLens) != len(wantLens) {
		t.Fatalf("unexpected frame 2 Read32Batch lengths: got %v, want %v", io.readBatchLens, wantLens)
	}
	for i, w := range wantLens {
		if io.readBatchLens[i] != w {
			t.Fatalf("batch[%d] len=%d, want %d (all=%v)", i, io.readBatchLens[i], w, io.readBatchLens)
		}
	}
	if ownsCalls != 1 {
		t.Fatalf("expected only 1 mid-band Owns call under SelfCheckedBatch, got %d", ownsCalls)
	}

	// Injected post-sequence owner corruption inside combined snapshotAndOwner must fail and retire.
	mem.written[0] = 0
	io.corruptGenOn = 3
	io.readBatchLens = nil
	if _, err := m.PresentFrame(context.Background(), frame); !errors.Is(err, ErrReaderIdentity) || !m.retired {
		t.Fatalf("expected retired ErrReaderIdentity on combined post-sequence corruption, got err=%v retired=%t", err, m.retired)
	}
}
