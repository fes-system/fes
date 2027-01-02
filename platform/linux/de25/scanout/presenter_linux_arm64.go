// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
)

// presenter borrows the active session's mapped grants. Their owner must
// stop the worker before unmapping either grant or retiring the shell.
type presenter struct {
	frames        chan chan displayFrame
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

// newPresenter binds the shared worker to a Linux session with an allocated
// scanout slot on the calling CPU. The grant owns the output mapping.
func newPresenter(frames chan chan displayFrame, window *WindowGrant, grant *Grant, display *mistershell.Display, hz uint32, turn uint8) (*cpuhdmi.Worker, error) {
	if window == nil || grant == nil || display == nil || (hz != 50 && hz != 60) || turn > 4 {
		return nil, errors.New("scanout: invalid presenter session")
	}
	b := &presenter{frames: frames, window: window, grant: grant, display: display, hz: hz}
	w := cpuhdmi.NewWorker(nil, b)
	w.SetSlotSession(NEON{})
	w.SetArcadeTurn(turn)
	return w, nil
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
	slot, err := b.grant.waitBackSlot(b.generation)
	if err == nil {
		// The previous publish is latched. Copy only on demand, on the worker
		// itself, before any subsequent publish can recycle the front slot.
		select {
		case reply := <-b.frames:
			info, pollErr := b.grant.Poll(b.generation)
			frame := displayFrame{err: pollErr}
			if pollErr == nil {
				frame = copyDisplayed(b.output, info, b.publishedCrop)
			}
			reply <- frame
		default:
		}
	}
	return slot, err
}
func (b *presenter) PublishScanoutSlot(slot uint8) (cpuhdmi.ScanoutInfo, error) {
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
	return b.PollScanout()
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
	frames       chan chan displayFrame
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
	s := &Session{frames: make(chan chan displayFrame), owner: owner, driver: d}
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
	s.worker, err = newPresenter(s.frames, s.window, s.grant, d.Display(), hz, d.DisplayTurn())
	if err != nil {
		return nil, err
	}
	if err = s.worker.Start(ctx, cpuhdmi.DefaultConfig()); err != nil {
		return nil, err
	}
	started = true
	return s, nil
}

func (s *Session) Close() error {
	var err error
	if s.worker != nil {
		err = s.worker.Stop(nil)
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

func (s *Session) CaptureDisplay(ctx context.Context) ([]byte, uint32, error) {
	reply := make(chan displayFrame, 1)
	select {
	case s.frames <- reply:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	select {
	case f := <-reply:
		return f.rgb, f.seq, f.err
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
}
