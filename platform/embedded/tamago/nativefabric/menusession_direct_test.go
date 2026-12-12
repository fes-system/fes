// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"encoding/binary"
	"errors"
	stdimage "image"
	"math/bits"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/scanout"
)

type nativeFabricDualConverter struct {
	mu           sync.Mutex
	frame        *stdimage.RGBA
	dstRegion    func() []byte
	mirrorRegion func() []byte
	dualCalls    int
	failOnCall   int
}

func (c *nativeFabricDualConverter) ConvertRGBAToXRGB(uintptr, int, uintptr, int, int, int) error {
	return errors.New("unexpected single-target fallback when DualRGBABandConverter is implemented")
}

func (c *nativeFabricDualConverter) ConvertRGBAToXRGBDual(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, mirrorBase uintptr, mirrorStride int, width, height int) error {
	c.mu.Lock()
	c.dualCalls++
	call := c.dualCalls
	frame := c.frame
	c.mu.Unlock()
	if c.failOnCall > 0 && call >= c.failOnCall {
		return errors.New("injected direct menu band failure")
	}
	dstBuf := c.dstRegion()
	mirBuf := c.mirrorRegion()
	var srcOff int
	if frame != nil {
		srcOff = int(srcBase - uintptr(unsafe.Pointer(&frame.Pix[0])))
	}
	dstOff := int(dstBase - uintptr(unsafe.Pointer(&dstBuf[0])))
	mirOff := int(mirrorBase - uintptr(unsafe.Pointer(&mirBuf[0])))

	// Fan out the band across 4 goroutines to exercise parallel band writes under -race.
	var wg sync.WaitGroup
	const workers = 4
	for w := 0; w < workers; w++ {
		y0 := (w * height) / workers
		y1 := ((w + 1) * height) / workers
		if y1 <= y0 {
			continue
		}
		wg.Add(1)
		go func(yBegin, yEnd int) {
			defer wg.Done()
			for y := yBegin; y < yEnd; y++ {
				dst := dstBuf[dstOff+y*dstStride:]
				mir := mirBuf[mirOff+y*mirrorStride:]
				if frame == nil {
					for x := 0; x < width*4; x += 4 {
						binary.LittleEndian.PutUint32(dst[x:], 0xff000000)
						binary.LittleEndian.PutUint32(mir[x:], 0xff000000)
					}
					continue
				}
				src := frame.Pix[srcOff+y*srcStride:]
				for x := 0; x < width*4; x += 4 {
					rgba := binary.LittleEndian.Uint32(src[x:])
					xrgb := bits.ReverseBytes32(rgba)>>8 | 0xff000000
					binary.LittleEndian.PutUint32(dst[x:], xrgb)
					binary.LittleEndian.PutUint32(mir[x:], xrgb)
				}
			}
		}(y0, y1)
	}
	wg.Wait()
	return nil
}

func TestMenuSessionOpenWithConverterAndCheckArena(t *testing.T) {
	f := newMenuFixture(t)
	conv := &nativeFabricDualConverter{
		dstRegion:    func() []byte { return f.v.readerMemoryRegion.Bytes },
		mirrorRegion: func() []byte { return f.v.menuExpected },
	}
	limits := scanout.MenuLimits{ReaderLimits: windowReadLimits(), PublicationTimeout: 4 * time.Second}
	s, err := f.v.OpenMenuSessionWithConverter(context.Background(), f.control, f.access, f.transfer, limits, conv)
	if err != nil {
		t.Fatal(err)
	}

	for slot := 0; slot < 2; slot++ {
		frame := menuFrame(byte(17 + slot*41))
		conv.mu.Lock()
		conv.frame = frame
		conv.mu.Unlock()
		obs, err := s.PresentFrame(context.Background(), frame)
		if err != nil {
			t.Fatalf("slot %d PresentFrame failed (checkArena must pass): %v", slot, err)
		}
		if obs.Slot != uint32(slot) || obs.Sequence != uint32(slot+1) {
			t.Fatalf("slot %d unexpected observation: %+v", slot, obs)
		}
	}
	if conv.dualCalls != 90 {
		t.Fatalf("expected 90 band calls across 2 frames, got %d", conv.dualCalls)
	}
	ret, err := s.Close()
	if err != nil || ret.Frames != 2 {
		t.Fatalf("Close=(%+v, %v)", ret, err)
	}
}

func TestMenuSessionConverterFailureRetiresAndClosesCleanly(t *testing.T) {
	f := newMenuFixture(t)
	conv := &nativeFabricDualConverter{
		dstRegion:    func() []byte { return f.v.readerMemoryRegion.Bytes },
		mirrorRegion: func() []byte { return f.v.menuExpected },
		failOnCall:   3,
	}
	limits := scanout.MenuLimits{ReaderLimits: windowReadLimits(), PublicationTimeout: 4 * time.Second}
	s, err := f.v.OpenMenuSessionWithConverter(context.Background(), f.control, f.access, f.transfer, limits, conv)
	if err != nil {
		t.Fatal(err)
	}
	frame := menuFrame(55)
	conv.mu.Lock()
	conv.frame = frame
	conv.mu.Unlock()
	if _, err := s.PresentFrame(context.Background(), frame); err == nil {
		t.Fatal("expected PresentFrame to fail on converter error")
	}
	ret, closeErr := s.Close()
	if closeErr == nil || ret != (MenuSessionReturn{}) {
		t.Fatalf("expected faulted Close without normal return receipt: ret=%+v err=%v", ret, closeErr)
	}
	if f.cpu.state.ResetMask != 15 || !f.cpu.state.MastersContained || f.cpu.independentStops == 0 {
		t.Fatalf("expected independent bridge closure after converter fault: state=%+v stops=%d", f.cpu.state, f.cpu.independentStops)
	}
}

func TestProgramServiceWithMenuBandConverter(t *testing.T) {
	var conv *nativeFabricDualConverter
	var fixture *programMenuFixture
	fixture = newProgramMenuFixtureContext(t, context.Background(), "", func(pf *programMenuFixture) {
		conv = &nativeFabricDualConverter{
			dstRegion:    func() []byte { return pf.r.f.loader.boot.readerMemoryRegion.Bytes },
			mirrorRegion: func() []byte { return pf.r.f.loader.boot.menuExpected },
		}
		origC64 := pf.configureC64
		pf.configureC64 = func(opts *ProgramMenuOptions) {
			if origC64 != nil {
				origC64(opts)
			}
			opts.BandConverter = conv
			// Startup loadMenu presents a blank initial frame into p.menu.frame before callers invoke PresentMenu.
			conv.mu.Lock()
			conv.frame = nil
			conv.mu.Unlock()
		}
	})
	if conv.dualCalls != 45 {
		t.Fatalf("expected initial menu startup frame to use BandConverter (45 bands), got %d", conv.dualCalls)
	}

	frame := menuFrame(101)
	conv.mu.Lock()
	// PresentMenu copies caller pixels into p.menu.frame before calling MenuSession.presentFrame.
	conv.frame = fixture.s.state.menu.frame
	conv.mu.Unlock()
	if err := fixture.s.PresentMenu(context.Background(), frame); err != nil {
		t.Fatalf("PresentMenu failed: %v", err)
	}
	if conv.dualCalls != 90 {
		t.Fatalf("expected 90 dual band calls after PresentMenu, got %d", conv.dualCalls)
	}
	if err := fixture.s.ParkMenu(context.Background()); err != nil {
		t.Fatalf("ParkMenu failed: %v", err)
	}
}
