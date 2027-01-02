// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"sync"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
)

// presenter borrows the active session's mapped grants. Their owner must
// stop the worker before unmapping either grant or retiring the shell.
type presenter struct {
	front         sync.Mutex
	crop          bool
	publishedCrop bool
	window        *WindowGrant
	grant         *Grant
	display       *mistershell.Display
	hz            uint32
	generation    uint64
	capture       []byte
	output        []byte
}

func (b *presenter) Open() (cpuhdmi.Mapping, error) {
	var m cpuhdmi.Mapping
	info, err := b.grant.Info()
	if err != nil {
		return m, err
	}
	if err = checkGeometry(info); err != nil {
		return m, err
	}
	capture, err := b.window.Slice(cpuhdmi.CaptureWindowOffset, cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes)
	if err != nil {
		return m, err
	}
	output, err := b.grant.Map(int(info.AllocationBytes))
	if err != nil {
		return m, err
	}
	b.generation = info.Generation
	b.capture, b.output = capture, output
	for i := range m.CaptureSlots {
		m.CaptureSlots[i] = uintptr(unsafe.Pointer(&capture[i*cpuhdmi.CaptureSlotBytes]))
	}
	for i := range m.ScanoutSlots {
		m.ScanoutSlots[i] = uintptr(unsafe.Pointer(&output[i*cpuhdmi.ScanoutSlotBytes]))
	}
	if direct, err := b.window.Slice(cpuhdmi.DirectWindowOffset, cpuhdmi.DirectWindowBytes); err == nil {
		m.DirectFrames = uintptr(unsafe.Pointer(&direct[0]))
	}
	return m, nil
}

func (b *presenter) Close() {
	b.front.Lock()
	defer b.front.Unlock()
	if b.output != nil {
		_ = b.grant.Unmap()
	}
	b.capture, b.output = nil, nil
}

func (b *presenter) ReadTrailerWord(slot, word int) uint32 {
	if slot < 0 || slot >= cpuhdmi.CaptureSlotCount || word < 0 || word >= 16 || b.capture == nil {
		return 0
	}
	off := slot*cpuhdmi.CaptureSlotBytes + cpuhdmi.CaptureTrailerOffset + word*4
	v := binary.LittleEndian.Uint32(b.capture[off:])
	b.window.Barrier()
	return v
}
func (b *presenter) ReadPalette(slot int, dst *[256]uint32) {
	if slot < 0 || slot >= cpuhdmi.CaptureSlotCount || b.capture == nil {
		return
	}
	off := slot*cpuhdmi.CaptureSlotBytes + cpuhdmi.CapturePaletteByteOffset
	for i := range dst {
		dst[i] = binary.LittleEndian.Uint32(b.capture[off+i*4:])
	}
	b.window.Barrier()
}
func (b *presenter) BackSlot() (uint8, error) {
	return b.grant.waitBackSlot(b.generation)
}
func (b *presenter) PublishScanoutSlot(slot uint8) (cpuhdmi.ScanoutInfo, error) {
	b.front.Lock()
	defer b.front.Unlock()
	info, err := b.grant.Poll(b.generation)
	if err != nil {
		return cpuhdmi.ScanoutInfo{}, err
	}
	if slot >= cpuhdmi.ScanoutSlotCount || uint32(slot) != info.BackSlot {
		return cpuhdmi.ScanoutInfo{}, errors.New("scanout: stale slot")
	}
	seq := info.AcceptedSequence + 1
	if seq == 0 {
		seq = 1
	}
	if err = b.grant.Publish(b.generation, seq, uint32(slot)); err != nil {
		return cpuhdmi.ScanoutInfo{}, err
	}
	b.publishedCrop = b.crop
	result, err := b.PollScanout()
	if err == nil && result.DisplayedSequence != seq {
		result.WaitDisplayed = func() (uint32, error) {
			if _, err := b.grant.waitBackSlot(b.generation); err != nil {
				return 0, err
			}
			current, err := b.PollScanout()
			if err == nil && current.DisplayedSequence != seq {
				return 0, errors.New("scanout: display sequence mismatch")
			}
			return current.DisplayedSequence, err
		}
	}
	return result, err
}
func (b *presenter) PollScanout() (cpuhdmi.ScanoutInfo, error) {
	info, err := b.grant.Poll(b.generation)
	return cpuhdmi.ScanoutInfo{DisplayedSequence: info.DisplayedSequence, Underflows: info.Underflows}, err
}
func (b *presenter) SetScanoutCrop(crop bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := b.display.SetSessionDisplayScanoutCrop(ctx, crop)
	if err == nil {
		b.crop = crop
	}
	return err
}
func (b *presenter) SetPresenterSuppressed(suppress bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return b.display.SetSessionDisplayPresenterSuppressed(ctx, suppress)
}
func (b *presenter) RefreshHz() uint32 { return b.hz }
func (b *presenter) Now() time.Time    { return time.Now() }

// Linux's DMA publish ioctl handles cache maintenance for the submitted slot.
func (b *presenter) CleanScanoutRange(int, uintptr) {}
func (b *presenter) WriteFence()                    { b.window.Barrier() }

// Session owns both DMA grants for the lifetime of an arcade game.
type Session struct {
	backend      *presenter
	driver       *mistershell.Driver
	enabledPlane *mistershell.Display
	pixels       []byte
	owner        *Owner
	window       *WindowGrant
	grant        *Grant
	worker       *cpuhdmi.Worker
}

func StartArcade(ctx context.Context, d *mistershell.Driver) (*Session, error) {
	owner, err := OpenOwner(DefaultDevicePath)
	if err != nil {
		return nil, err
	}
	s := &Session{owner: owner, driver: d}
	started := false
	defer func() {
		if !started {
			_ = s.Close()
		}
	}()
	abi, err := owner.WindowABI()
	if err != nil {
		return nil, err
	}
	if abi != WindowVersion {
		return nil, fmt.Errorf("scanout: window ABI %d, need %d", abi, WindowVersion)
	}
	s.window, err = owner.AllocWindow()
	if err != nil {
		return nil, err
	}
	info, err := s.window.Info()
	if err != nil {
		return nil, err
	}
	if err = s.window.Map(int(info.Span)); err != nil {
		return nil, err
	}
	// fes_de25_window_reset_hold releases the machine only if the
	// grant is valid while RUN is still low and the ports are drained.
	if err = d.Start(ctx); err != nil {
		return nil, fmt.Errorf("start granted shell: %w", err)
	}
	enabled, err := computer.EnableDisplayPlane(ctx, d.Display())
	if err != nil {
		return nil, fmt.Errorf("enable arcade plane: %w", err)
	}
	if enabled {
		s.enabledPlane = d.Display()
	}
	s.grant, err = owner.AllocGrant()
	if err != nil {
		return nil, err
	}
	grantInfo, err := s.grant.Info()
	if err != nil {
		return nil, err
	}
	hz, err := s.grant.arcadeRefresh(grantInfo.Generation)
	if err != nil {
		return nil, err
	}
	turn := d.DisplayTurn()
	if (hz != 50 && hz != 60) || turn > 4 {
		return nil, errors.New("scanout: invalid presenter session")
	}
	s.backend = &presenter{window: s.window, grant: s.grant, display: d.Display(), hz: hz}
	s.worker = cpuhdmi.NewWorker(nil, s.backend)
	s.worker.SetSlotSession(&NEON{})
	s.worker.SetArcadeTurn(turn)
	cfg := cpuhdmi.DefaultConfig()
	cfg.Mode = cpuhdmi.ModeBeam
	cfg.CPU = -1
	if err = s.worker.Start(ctx, cfg); err != nil {
		return nil, err
	}
	started = true
	return s, nil
}

// Presenter returns the active worker. Engine operations serialize changes
// to the worker with media loads and teardown of the session grants.
func (s *Session) Presenter() *cpuhdmi.Worker { return s.worker }

func (s *Session) Close() error {
	var err error
	if s.worker != nil {
		err = s.worker.Stop(nil)
		if st := s.worker.Status(); st.DeinterlacedEven+st.DeinterlacedOdd > 0 {
			fmt.Fprintf(os.Stderr, "DE25 CPU-HDMI deinterlaced fields: even=%d odd=%d last source=%dx%d\n", st.DeinterlacedEven, st.DeinterlacedOdd, st.SourceWidth, st.SourceHeight)
		}
	}
	// The FPGA only acknowledges window revoke once execution is held
	// and outstanding writes have drained. Stop capture before REAP.
	if s.window != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err = errors.Join(err, s.driver.Quiesce(ctx))
		cancel()
	}
	// The owner idleness check covers both grants. Close the window
	// descriptor before retiring scanout, in the kernel's revoke order.
	if s.window != nil {
		err = errors.Join(err, waitDrain(s.owner.ReapWindow), s.window.Close())
	}
	if s.grant != nil {
		err = errors.Join(err, s.owner.retireScanout(s.grant))
	}
	if s.enabledPlane != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, planeErr := s.enabledPlane.QuiesceSessionDisplay(ctx)
		err = errors.Join(err, planeErr)
	}
	return errors.Join(err, s.owner.Close())
}

func (s *Session) Picture() image.Rectangle { return s.worker.Picture() }
func (s *Session) Submit(ctx context.Context, pixels []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(pixels) != 0 && len(pixels) != cpuhdmi.OutWidth*cpuhdmi.OutHeight*4 {
		return errors.New("scanout: invalid overlay geometry")
	}
	if len(pixels) == 0 {
		s.worker.SetOverlay(nil)
	} else {
		view := cpuhdmi.OverlayView{Pixels: uintptr(unsafe.Pointer(&pixels[0])), StrideWords: cpuhdmi.OutWidth, LeftNonEmpty: true, RightNonEmpty: true, CenterNonEmpty: true}
		for i := range view.RowCenterNonEmpty {
			view.RowCenterNonEmpty[i] = 1
		}
		s.worker.SetOverlay(&view)
	}
	s.pixels = pixels
	return nil
}

// RefreshTurn picks up the game-specific MRA orientation without cycling
// the capture grant or resetting the running machine.
func (s *Session) RefreshTurn() { s.worker.SetArcadeTurn(s.driver.DisplayTurn()) }

func (s *Session) CaptureDisplay(ctx context.Context) (pixels []byte, sequence uint32, err error) {
	defer func() {
		if err != nil {
			status := s.worker.Status()
			fmt.Fprintf(os.Stderr, "DE25 arcade capture failed: %v state=%s error=%q presented=%d observed=%d races=%d displayed=%d\n", err, status.State, status.Error, status.FramesPresented, status.SourceFramesObserved, status.SlotRaces, status.LastDisplayedSequence)
		}
	}()
	// Keep the front slot stable even when the game is paused. Only
	// publication and unmapping need to wait for the copy, not rendering.
	f := s.backend.snapshot(ctx)
	return f.rgb24(), f.seq, f.err
}

func (b *presenter) snapshot(ctx context.Context) displayFrame {
	b.front.Lock()
	defer b.front.Unlock()
	if err := ctx.Err(); err != nil {
		return displayFrame{err: err}
	}
	if _, err := b.grant.waitBackSlot(b.generation); err != nil {
		return displayFrame{err: err}
	}
	info, err := b.grant.Poll(b.generation)
	if err != nil {
		return displayFrame{err: err}
	}
	return copyDisplayed(b.output, info, b.publishedCrop)
}
