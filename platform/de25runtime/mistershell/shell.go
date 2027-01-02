// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

const (
	targetFileIO uint8 = 0
	targetUserIO uint8 = 1
	targetOSD    uint8 = 2

	maxConfigBytes      = 4096
	mediaChunkBytes     = 4096
	defaultMediaTimeout = 30 * time.Second
	ownedGpoMask        = g.FesMisterShellGpStrobeMask | g.FesMisterShellGpFileSelectMask | g.FesMisterShellGpOsdSelectMask | g.FesMisterShellGpUserSelectMask | g.FesMisterShellGpDataMask
)

var (
	// ErrIdentity indicates the FPGA image is missing or mismatches fes.mister-shell.
	ErrIdentity = errors.New("mistershell: FPGA image differs from fes.mister-shell")
	// ErrProtocol indicates a transport or protocol error during shell I/O.
	ErrProtocol = errors.New("mistershell: shell transport or protocol error")
)

// IO reads and writes peripheral-relative 32-bit registers in the fes.mister-shell
// MMIO aperture (0x00..0x28).
type IO interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

type batchIO interface {
	WithMisterShellBatch(func(computer.IO) error) error
}

func withBatch(base IO, fn func(IO) error) error {
	if b, ok := base.(batchIO); ok {
		return b.WithMisterShellBatch(func(io computer.IO) error {
			return fn(io)
		})
	}
	return fn(base)
}

// Driver owns the GP SPI control channel and Display channel for one open
// fes.mister-shell session.
type Driver struct {
	mu                        sync.Mutex
	io                        IO
	limits                    computer.Limits
	minor                     uint16
	gpo                       uint32
	wide                      bool
	config                    string
	coreName                  string
	joystick                  []JoystickEntry
	padActions                map[string]string
	options                   []statusOption
	statusWords               [8]uint16
	statusBaseline            [8]uint16
	fileSent                  bool
	running                   bool
	arcadeTurn                uint8
	audioCapOverflowRemaining int
	display                   *Display

	discMu     sync.Mutex
	discCancel context.CancelFunc
	discDone   chan struct{}
	psx        *psxDisc
	megacd     *megaCdDrive
	pcecd      *PceCd
	discErr    error
}

// Open validates the fes.mister-shell hardware block, synchronizes with the
// MiSTer core magic, detects wide FileIO support, reads the core's configuration
// string, and holds the core in MiSTer reset (UIO 0x1E = 1) ready for setup.
func Open(ctx context.Context, io IO, limits computer.Limits, declaredMinor uint16) (*Driver, error) {
	if ctx == nil || io == nil || limits.Now == nil || limits.Yield == nil || limits.Timeout <= 0 {
		return nil, computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d := &Driver{
		io:      io,
		limits:  limits,
		display: &Display{io: io, limits: limits},
	}
	deadline := d.opDeadline(ctx, 0)
	if err := d.identify(ctx, declaredMinor, deadline); err != nil {
		return nil, err
	}
	if err := d.setRun(ctx, false, deadline); err != nil {
		return nil, err
	}
	if err := d.synchronizeCore(ctx, deadline); err != nil {
		return nil, err
	}
	if err := d.readWide(ctx, deadline); err != nil {
		return nil, err
	}
	req := make([]uint16, 1+maxConfigBytes)
	req[0] = 0x14
	resp, err := d.exchange(ctx, targetUserIO, req, deadline)
	if err != nil {
		return nil, err
	}
	d.config = ConfigString(resp)
	d.coreName = CoreName(d.config)
	if d.coreName == "" {
		return nil, fmt.Errorf("%w: MiSTer core returned an empty configuration string", ErrIdentity)
	}
	d.joystick, d.padActions = joystickBindings(d.config, "", "")
	d.options = parseOptions(d.config)
	if err := d.status(ctx, d.statusWords, true, deadline); err != nil {
		return nil, err
	}
	return d, nil
}

// Display returns the independent fes.video.session-display channel hosted by
// this MiSTer shell instance.
func (d *Driver) Display() *Display {
	if d == nil {
		return nil
	}
	return d.display
}

// Minor returns the hardware fes.mister-shell ABI minor version observed at Open.
func (d *Driver) Minor() uint16 {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.minor
}

// Config returns the core's raw MiSTer configuration string.
func (d *Driver) Config() string {
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.config
}

// PadActions reports the live joystick map, including the loaded arcade
// title. Each load replaces the map; callers receive a private snapshot.
func (d *Driver) PadActions() map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.padActions)
}

// CoreName returns the first field of the core's configuration string.
func (d *Driver) CoreName() string {
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.coreName
}

// Wide reports whether the core uses 16-bit File I/O words (hps_io WIDE=1).
func (d *Driver) Wide() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.wide
}

// Start releases CONTROL.RUN and clears the core's MiSTer reset status bit.
func (d *Driver) Start(ctx context.Context) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, 0)
	if err := d.setRun(ctx, true, deadline); err != nil {
		return err
	}
	return d.status(ctx, d.statusWords, false, deadline)
}

// WaitVideoReady polls STATUS until VIDEO_READY asserts, failing immediately on FAULT.
func (d *Driver) WaitVideoReady(ctx context.Context) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, 0)
	return d.poll(ctx, deadline, "video ready", func() (bool, error) {
		st, err := d.io.Read32(g.FesMisterShellStatusOffset)
		if err != nil {
			return false, err
		}
		if st&g.FesMisterShellStatusFault != 0 {
			return false, fmt.Errorf("%w: MiSTer shell reported hardware fault (status=%#x)", ErrProtocol, st)
		}
		return st&g.FesMisterShellStatusVideoReady != 0, nil
	})
}

// Quiesce stops any active disc worker and clears CONTROL.RUN, holding the core in reset.
func (d *Driver) Quiesce(ctx context.Context) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	d.StopDisc()
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, 0)
	return d.setRun(ctx, false, deadline)
}

// HasActiveDisc reports whether a PSX, Mega-CD, or PC Engine CD disc transport is currently bound.
func (d *Driver) HasActiveDisc() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.psx != nil || d.megacd != nil || d.pcecd != nil
}

// DiscError returns any background error reported by the disc polling worker.
func (d *Driver) DiscError() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.discErr
}

// ReadBackup drains the active disc core's persistent backup (PSX memory card
// or Mega-CD internal BRAM) while the core is still running.
func (d *Driver) ReadBackup(ctx context.Context) ([]byte, error) {
	if d == nil || ctx == nil {
		return nil, computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	switch {
	case d.psx != nil:
		return d.psx.readMemcard(ctx, d, deadline)
	case d.megacd != nil:
		return d.megacd.readBackup(ctx, d, deadline)
	default:
		return nil, fmt.Errorf("%w: no active disc backup", computer.ErrArgument)
	}
}

// StopDisc stops the background disc polling goroutine without holding d.mu.
func (d *Driver) StopDisc() {
	if d == nil {
		return
	}
	d.discMu.Lock()
	cancel := d.discCancel
	done := d.discDone
	d.discCancel = nil
	d.discDone = nil
	d.discMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	d.mu.Lock()
	pce := d.pcecd
	d.pcecd = nil
	d.mu.Unlock()
	if pce != nil {
		_ = pce.Close()
	}
}

// Caller holds d.mu.
func (d *Driver) startDiscWorker() {
	d.discMu.Lock()
	if d.discCancel != nil {
		d.discMu.Unlock()
		return
	}
	discCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	d.discCancel = cancel
	d.discDone = done
	d.discMu.Unlock()

	go func() {
		defer close(done)
		timer := time.NewTimer(time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-discCtx.Done():
				return
			case <-timer.C:
			}
			d.mu.Lock()
			if discCtx.Err() != nil {
				d.mu.Unlock()
				return
			}
			now := d.limits.Now()
			deadline := now.Add(time.Second)
			var err error
			switch {
			case d.megacd != nil:
				err = d.megacd.poll(discCtx, d, now, deadline)
			case d.psx != nil:
				err = d.psx.poll(discCtx, d, deadline)
			case d.pcecd != nil:
				_, err = d.sdServe(discCtx, d.wide, d.pcecd, deadline)
			default:
				d.mu.Unlock()
				return
			}
			if err != nil && discCtx.Err() == nil {
				d.discErr = err
				d.mu.Unlock()
				return
			}
			d.mu.Unlock()
			timer.Reset(time.Millisecond)
		}
	}()
}

// SetButtons maps FES gamepad bits (Up=0x1..R=0x800) to MiSTer joystick 0
// bits and sends UIO command 0x02.
func (d *Driver) SetButtons(ctx context.Context, mask uint16) error {
	return d.SetButtonsForPort(ctx, 0, mask)
}

// SetButtonsForPort maps FES gamepad bits to MiSTer joystick port 0..3
// (UIO_JOYSTICK0=0x02, 1=0x03, 2=0x10, 3=0x11).
func (d *Driver) SetButtonsForPort(ctx context.Context, port uint8, mask uint16) error {
	return d.SetPadForPort(ctx, port, mask, 0, 0)
}

// SetPadForPort is SetButtonsForPort for a pad with sticks: the right stick
// (-127..127) also presses the buttons whose jn entry names one of its
// directions, past half way.
func (d *Driver) SetPadForPort(ctx context.Context, port uint8, mask uint16, rightX, rightY int8) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	var cmd uint16
	switch port {
	case 0:
		cmd = 0x02
	case 1:
		cmd = 0x03
	case 2:
		cmd = 0x10
	case 3:
		cmd = 0x11
	default:
		return fmt.Errorf("%w: invalid joystick port %d", computer.ErrArgument, port)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	const pushed = 63
	buttons := uint32(mask)
	if rightY <= -pushed {
		buttons |= padRightStickUp
	}
	if rightX >= pushed {
		buttons |= padRightStickRight
	}
	if rightY >= pushed {
		buttons |= padRightStickDown
	}
	if rightX <= -pushed {
		buttons |= padRightStickLeft
	}
	var joystick uint32
	for _, entry := range d.joystick {
		if buttons&entry.PadBit != 0 {
			joystick |= entry.CoreBit
		}
	}
	deadline := d.opDeadline(ctx, 0)
	_, err := d.exchange(ctx, targetUserIO, []uint16{cmd, uint16(joystick), uint16(joystick >> 16)}, deadline)
	return err
}

// SetAnalog sends left (UIO_ASTICK 0x1a) and right (UIO_ASTICK_2 0x3d) analog
// stick coordinates (-127..127, right and down positive) for port 0..3.
func (d *Driver) SetAnalog(ctx context.Context, port uint8, leftX, leftY, rightX, rightY int8) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	if port > 3 {
		return fmt.Errorf("%w: invalid analog joystick port %d", computer.ErrArgument, port)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	pack := func(x, y int8) uint16 {
		return uint16(uint8(y))<<8 | uint16(uint8(x))
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// The N64's stick moves in an octagon, which its games expect.
	if strings.EqualFold(d.coreName, "N64") {
		leftX, leftY = n64Stick(leftX, leftY)
	}
	deadline := d.opDeadline(ctx, 0)
	if _, err := d.exchange(ctx, targetUserIO, []uint16{0x1a, uint16(port), pack(leftX, leftY)}, deadline); err != nil {
		return err
	}
	_, err := d.exchange(ctx, targetUserIO, []uint16{0x3d, uint16(port), pack(rightX, rightY)}, deadline)
	return err
}

// SdramChips returns the number of board SDRAM chips exposed by the shell (1 or 2).
func (d *Driver) SdramChips() (int, error) {
	if d == nil {
		return 1, computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.minor < 7 {
		return 1, nil
	}
	status, err := d.io.Read32(g.FesMisterShellStatusOffset)
	if err != nil {
		return 1, err
	}
	if status&g.FesMisterShellStatusSdramTwoChips != 0 {
		return 2, nil
	}
	return 1, nil
}

// PictureShape reads the core's VIDEO_ARX/VIDEO_ARY (1.8+) and screen rotation
// (1.9+: 0 none, 1 clockwise, 2 anticlockwise, 3 upside down).
// Returns ok=false on shell images older than 1.8.
func (d *Driver) PictureShape() (arx, ary uint16, rotation uint8, ok bool, err error) {
	if d == nil {
		return 0, 0, 0, false, computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.minor < 8 {
		return 0, 0, 0, false, nil
	}
	shape, err := d.io.Read32(g.FesMisterShellAspectOffset)
	if err != nil {
		return 0, 0, 0, false, err
	}
	arx = uint16((shape >> 16) & 0x1fff)
	ary = uint16(shape & 0x1fff)
	rotation = uint8((shape >> 29) & 3)
	return arx, ary, rotation, true, nil
}

// SetOsd toggles the core's OSD_STATUS (fes.mister-shell 1.12+).
func (d *Driver) SetOsd(ctx context.Context, open bool) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.minor < 12 {
		return fmt.Errorf("%w: shell minor %d lacks OSD_STATUS (requires 1.12)", computer.ErrArgument, d.minor)
	}
	cmd := uint16(0x40)
	if open {
		cmd = 0x41
	}
	deadline := d.opDeadline(ctx, 0)
	_, err := d.exchange(ctx, targetOSD, []uint16{cmd}, deadline)
	return err
}

// ArcadeTurn returns the display rotation turn (0..4) from the last loaded
// FESMRA1 arcade launch stream.
func (d *Driver) ArcadeTurn() uint8 {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.arcadeTurn
}

// DisplayTurn resolves the MRA turn for presentation. Zero delegates to
// the core, while explicit horizontal (1) overrides even a vertical core.
func (d *Driver) DisplayTurn() uint8 {
	if turn := d.ArcadeTurn(); turn != 0 {
		return turn
	}
	_, _, rotation, ok, err := d.PictureShape()
	if err != nil || !ok {
		return 0
	}
	return rotation + 1
}

// LoadMedia sends bytes to the core's first visible file slot using MiSTer File
// I/O (0x55/0x56/0x53/0x54/0x53), matching Main_MiSTer and Linux De25MisterShellCoreDriver.
// LoadArcade validates a FESMRA1 arcade launch stream, holds the core in
// reset (status bit 0), sends each download in order (followed by optional
// NVRAM save bytes capped to NVRAMSize), and releases reset.
func (d *Driver) LoadArcade(ctx context.Context, stream, save []byte) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	plan, err := PlanArcadeLoad(stream)
	if err != nil {
		return fmt.Errorf("%w: %v", computer.ErrArgument, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	if err := d.status(ctx, d.statusWords, true, deadline); err != nil {
		return err
	}
	d.fileSent = true
	for _, dl := range plan.Downloads {
		if err := d.sendFile(ctx, FileEntry{Slot: dl.Index}, stream[dl.Offset:dl.Offset+dl.Size], deadline); err != nil {
			return err
		}
	}
	if len(save) > 0 && plan.NVRAMSize > 0 {
		n := len(save)
		if n > plan.NVRAMSize {
			n = plan.NVRAMSize
		}
		if err := d.sendFile(ctx, FileEntry{Slot: plan.NVRAMIndex}, save[:n], deadline); err != nil {
			return err
		}
	}
	if err := d.status(ctx, d.statusWords, false, deadline); err != nil {
		return err
	}
	d.joystick, d.padActions = joystickBindings(d.config, plan.ButtonNames, plan.ButtonDefaults)
	d.arcadeTurn = plan.Turn
	return nil
}

// LoadNeoGeo validates an FESNEO1 container, latches MVS/128MB SDRAM state
// while holding reset, streams each section in order (always closing 0x53/0
// even after a failed word), writes NeoGeoConfigRecord, and releases reset.
func (d *Driver) LoadNeoGeo(ctx context.Context, container []byte) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	chips, err := d.SdramChips()
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.wide {
		return fmt.Errorf("%w: the NEOGEO core's file port is not WIDE", computer.ErrArgument)
	}
	load, err := NeoGeoPlan(container, uint32(chips)*NeoGeoSdramChipBytes)
	if err != nil {
		return fmt.Errorf("%w: %v", computer.ErrArgument, err)
	}
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	if load.MVS {
		d.statusWords[0] |= 0x2
	} else {
		d.statusWords[0] &^= 0x2
	}
	if err := d.status(ctx, d.statusWords, true, deadline); err != nil {
		return err
	}
	if chips == 2 {
		if _, err := d.exchange(ctx, targetUserIO, []uint16{0x31, 0x8003}, deadline); err != nil {
			return err
		}
	}
	sendConfig := func(cfg uint32) error {
		rec := NeoGeoConfigRecord(cfg)
		if _, err := d.exchange(ctx, targetFileIO, []uint16{0x55, 10}, deadline); err != nil {
			return err
		}
		if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0xff}, deadline); err != nil {
			return err
		}
		words := make([]uint16, 1+len(rec))
		words[0] = 0x54
		copy(words[1:], rec)
		_, sendErr := d.exchange(ctx, targetFileIO, words, deadline)
		_, endErr := d.exchange(ctx, targetFileIO, []uint16{0x53, 0}, deadline)
		if sendErr != nil {
			return sendErr
		}
		return endErr
	}
	d.fileSent = true
	if err := sendConfig(0); err != nil {
		return err
	}
	for _, section := range load.Sections {
		if _, err := d.exchange(ctx, targetFileIO, []uint16{0x55, uint16(section.Index)}, deadline); err != nil {
			return err
		}
		if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0xff}, deadline); err != nil {
			return err
		}
		step := mediaChunkBytes
		if section.Kind == NeoGeoBytesKind {
			step = mediaChunkBytes / 2
		}
		var secErr error
		for at := 0; secErr == nil && at < section.Padded; at += step {
			count := step
			if at+count > section.Padded {
				count = section.Padded - at
			}
			chunk := NeoGeoWords(container, section, at, count)
			words := make([]uint16, 1+len(chunk))
			words[0] = 0x54
			copy(words[1:], chunk)
			secErr = d.exchangeNoReply(ctx, targetFileIO, words, deadline)
		}
		// End the download even after a failed word, so the core leaves it.
		_, endErr := d.exchange(ctx, targetFileIO, []uint16{0x53, 0}, deadline)
		if secErr != nil {
			return secErr
		}
		if endErr != nil {
			return endErr
		}
	}
	if err := sendConfig(load.Config); err != nil {
		return err
	}
	return d.status(ctx, d.statusWords, false, deadline)
}

// LoadPceDisc loads a PC Engine CD System Card BIOS and mounts a PceCd image
// read-only on SD slot 0 while holding reset, then starts the SCSI poll worker.
// bios may be raw 256 KiB or prefixed with PceCdHeader (FESPCD1).
func (d *Driver) LoadPceDisc(ctx context.Context, bios []byte, disc *PceCd) error {
	if d == nil || ctx == nil || disc == nil {
		return computer.ErrArgument
	}
	card := bios
	if HasPceCdHeader(card) {
		card = card[len(PceCdHeader):]
	}
	if len(card) != PceCdBiosBytes {
		return fmt.Errorf("%w: invalid PC Engine CD System Card size %d", computer.ErrArgument, len(card))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	if !d.wide || !strings.EqualFold(d.coreName, "PCE") {
		d.mu.Unlock()
		return fmt.Errorf("%w: PC Engine core lacks WIDE CD drive support", computer.ErrArgument)
	}
	d.mu.Unlock()
	d.StopDisc()
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	d.fileSent = true
	// Keep the CPU in reset until both the System Card and drive are ready.
	if err := d.status(ctx, d.statusWords, true, deadline); err != nil {
		return err
	}
	if err := d.sendFile(ctx, FileEntry{Slot: 0}, card, deadline); err != nil {
		return err
	}
	if err := d.sdMount(ctx, 0, disc.Size(), true, deadline); err != nil {
		return err
	}
	if err := d.status(ctx, d.statusWords, false, deadline); err != nil {
		return err
	}
	d.pcecd = disc
	d.discErr = nil
	d.startDiscWorker()
	return nil
}

// LoadN64 prepares an N64 cartridge in-place (byte-swap to .z64, database
// patches, CIC/PAL/save/pak flags), updates core status bits, sends any
// FESBOOT1 boot ROMs, and streams the prepared ROM over FileIO burst.
func (d *Driver) LoadN64(ctx context.Context, cartridge Cartridge, extension string, resolve OptionResolver) (N64Game, error) {
	if d == nil || ctx == nil || len(cartridge.game) == 0 {
		return N64Game{}, computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return N64Game{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.wide {
		return N64Game{}, fmt.Errorf("%w: the N64 core's file port is not WIDE", computer.ErrArgument)
	}
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	hideMask, err := d.menuMask(ctx, deadline)
	if err != nil {
		return N64Game{}, err
	}
	entry, ok := firstFileEntry(d.config, uint32(hideMask), extension)
	if !ok {
		return N64Game{}, fmt.Errorf("%w: MiSTer core offers no visible file entry", computer.ErrArgument)
	}
	// Prepare on a copy so a failed option apply or transfer never mutates caller bytes.
	rom := append([]byte(nil), cartridge.game...)
	game, err := N64Prepare(rom)
	if err != nil {
		return N64Game{}, fmt.Errorf("%w: %v", computer.ErrArgument, err)
	}
	if resolve != nil {
		if err := d.configureOptions(ctx, resolve, true); err != nil {
			return N64Game{}, err
		}
	}
	N64StatusOptions(&d.statusWords, game)
	d.statusBaseline = [8]uint16{}
	// Record N64 database-derived fields so ConfigureOptions preserves them
	// when a user option refresh does not explicitly override them.
	for _, field := range [][2]int{{49, 3}, {65, 4}, {70, 8}, {79, 2}} {
		for bit := field[0]; bit < field[0]+field[1]; bit++ {
			w, m := bit/16, uint16(1)<<(bit%16)
			d.statusBaseline[w] |= d.statusWords[w] & m
		}
	}
	if err := d.status(ctx, d.statusWords, false, deadline); err != nil {
		return N64Game{}, err
	}
	d.fileSent = true
	for _, boot := range cartridge.boot {
		if err := d.sendFile(ctx, FileEntry{Slot: boot.index}, boot.data, deadline); err != nil {
			return N64Game{}, err
		}
	}
	if err := d.sendFile(ctx, entry, rom, deadline); err != nil {
		return N64Game{}, err
	}
	return game, nil
}

// LoadMedia parses and sends a cartridge or bootable media stream.
func (d *Driver) LoadMedia(ctx context.Context, data []byte) error {
	cartridge, err := ParseCartridge(data)
	if err != nil {
		return err
	}
	return d.LoadCartridge(ctx, cartridge, "", nil)
}

// LoadCartridge selects the advertised file type and applies the incoming
// title's settings before issuing FileIO. A rejected transfer leaves the prior
// cartridge and its switches intact. The resolver must not call the driver.
func (d *Driver) LoadCartridge(ctx context.Context, cartridge Cartridge, extension string, resolve OptionResolver) error {
	if d == nil || ctx == nil || len(cartridge.game) == 0 {
		return computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, defaultMediaTimeout)

	hideMask, err := d.menuMask(ctx, deadline)
	if err != nil {
		return err
	}
	entry, ok := firstFileEntry(d.config, uint32(hideMask), extension)
	if !ok {
		return fmt.Errorf("%w: MiSTer core offers no visible file entry", computer.ErrArgument)
	}
	if resolve != nil {
		if err := d.configureOptions(ctx, resolve, true); err != nil {
			return err
		}
	}
	d.fileSent = true
	for _, boot := range cartridge.boot {
		if err := d.sendFile(ctx, FileEntry{Slot: boot.index}, boot.data, deadline); err != nil {
			return err
		}
	}
	return d.sendFile(ctx, entry, cartridge.game, deadline)
}

// A boot ROM has a fixed index and no extension command.
func (d *Driver) sendFile(ctx context.Context, entry FileEntry, data []byte, deadline time.Time) error {
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x55, uint16(entry.Slot)}, deadline); err != nil {
		return err
	}
	if entry.Extension != "" {
		dotExt := "." + entry.Extension
		upperChar := func(i int) uint16 {
			if i >= len(dotExt) {
				return 0
			}
			b := dotExt[i]
			if b >= 'a' && b <= 'z' {
				b -= 'a' - 'A'
			}
			return uint16(b)
		}
		if _, err := d.exchange(ctx, targetFileIO, []uint16{0x56, upperChar(0)<<8 | upperChar(1), upperChar(2)<<8 | upperChar(3)}, deadline); err != nil {
			return err
		}
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0xff}, deadline); err != nil {
		return err
	}

	var sendErr error
	chunkWordsCap := 1 + mediaChunkBytes
	if d.wide {
		chunkWordsCap = 1 + (mediaChunkBytes+1)/2
	}
	words := make([]uint16, 0, chunkWordsCap)
	for offset := 0; sendErr == nil && offset < len(data); {
		end := offset + mediaChunkBytes
		if end > len(data) {
			end = len(data)
		}
		words = words[:0]
		words = append(words, 0x54)
		for offset < end {
			w := uint16(data[offset])
			offset++
			if d.wide && offset < end {
				w |= uint16(data[offset]) << 8
				offset++
			}
			words = append(words, w)
		}
		sendErr = d.exchangeNoReply(ctx, targetFileIO, words, deadline)
	}
	// Always terminate the download even after a failed chunk so the core closes FileIO.
	_, endErr := d.exchange(ctx, targetFileIO, []uint16{0x53, 0}, deadline)
	if sendErr != nil {
		return sendErr
	}
	return endErr
}

// ReadUart drains up to maxBytes bytes from the MiSTer shell 1.2+ UART FIFO.
// It returns the bytes read and whether FIFO overflow was flagged.
func (d *Driver) ReadUart(maxBytes int) ([]byte, bool, error) {
	if d == nil || maxBytes <= 0 {
		return nil, false, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.minor < 2 {
		return nil, false, nil
	}
	knownMask := g.FesMisterShellUartValid | g.FesMisterShellUartOverflow | g.FesMisterShellUartDataMask
	var out []byte
	overflow := false
	for i := 0; i < maxBytes; i++ {
		word, err := d.io.Read32(g.FesMisterShellUartOffset)
		if err != nil {
			return out, overflow, err
		}
		if word&^knownMask != 0 {
			return out, overflow, fmt.Errorf("%w: UART word has unknown bits (%#x)", ErrProtocol, word)
		}
		if word&g.FesMisterShellUartValid == 0 {
			break
		}
		if word&g.FesMisterShellUartOverflow != 0 {
			overflow = true
		}
		out = append(out, byte(word&g.FesMisterShellUartDataMask))
	}
	return out, overflow, nil
}

func (d *Driver) opDeadline(ctx context.Context, minTimeout time.Duration) time.Time {
	timeout := d.limits.Timeout
	if minTimeout > timeout {
		timeout = minTimeout
	}
	if ctxDeadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(ctxDeadline); rem > 0 {
			if minTimeout > 0 && rem > timeout {
				timeout = rem
			} else if minTimeout == 0 && rem < timeout {
				timeout = rem
			}
		}
	}
	return d.limits.Now().Add(timeout)
}

func (d *Driver) poll(ctx context.Context, deadline time.Time, phase string, fn func() (bool, error)) error {
	last := d.limits.Now()
	for {
		done, err := fn()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		now := d.limits.Now()
		if now.Before(last) {
			return fmt.Errorf("%w: backwards clock during %s", computer.ErrLimit, phase)
		}
		if !now.Before(deadline) {
			return fmt.Errorf("%w: timeout waiting for %s", computer.ErrLimit, phase)
		}
		last = now
		d.limits.Yield()
	}
}

func (d *Driver) identify(ctx context.Context, declaredMinor uint16, deadline time.Time) error {
	id, err := d.io.Read32(g.FesMisterShellIdOffset)
	if err != nil {
		return err
	}
	version, err := d.io.Read32(g.FesMisterShellVersionOffset)
	if err != nil {
		return err
	}
	if id != g.FesMisterShellIdentity || uint16(version>>16) != g.FesMisterShellABIMajor || uint16(version&0xffff) < declaredMinor {
		return fmt.Errorf("%w: id=%#x version=%#x want_minor>=%d", ErrIdentity, id, version, declaredMinor)
	}
	d.minor = uint16(version & 0xffff)
	fault, err := d.io.Read32(g.FesMisterShellFaultOffset)
	if err != nil {
		return err
	}
	if fault != 0 {
		if err := d.io.Write32(g.FesMisterShellFaultOffset, fault); err != nil {
			return err
		}
	}
	gpo, err := d.io.Read32(g.FesMisterShellGpoOffset)
	if err != nil {
		return err
	}
	d.gpo = gpo
	if err := ctx.Err(); err != nil {
		return err
	}
	if !d.limits.Now().Before(deadline) {
		return fmt.Errorf("%w: timeout during identify", computer.ErrLimit)
	}
	return nil
}

func (d *Driver) writeGPO(ctx context.Context, io IO, value uint32, deadline time.Time) error {
	if err := d.poll(ctx, deadline, "gpo ready", func() (bool, error) {
		st, err := io.Read32(g.FesMisterShellStatusOffset)
		if err != nil {
			return false, err
		}
		return st&g.FesMisterShellStatusGpoBusy == 0, nil
	}); err != nil {
		return err
	}
	if err := io.Write32(g.FesMisterShellGpoOffset, value); err != nil {
		return err
	}
	d.gpo = value
	return nil
}

func (d *Driver) setRun(ctx context.Context, run bool, deadline time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !d.limits.Now().Before(deadline) {
		return fmt.Errorf("%w: timeout before control run=%t", computer.ErrLimit, run)
	}
	want := uint32(0)
	if run {
		want = g.FesMisterShellControlRun
	}
	if err := d.io.Write32(g.FesMisterShellControlOffset, want); err != nil {
		return err
	}
	control, err := d.io.Read32(g.FesMisterShellControlOffset)
	if err != nil {
		return err
	}
	if control&g.FesMisterShellControlRun != want {
		return fmt.Errorf("%w: MiSTer shell RUN=%t did not take (control=%#x)", ErrProtocol, run, control)
	}
	d.running = run
	return nil
}

func (d *Driver) synchronizeCore(ctx context.Context, deadline time.Time) error {
	low := d.gpo &^ g.FesMisterShellGpCoreIdStrobeMask
	if err := d.writeGPO(ctx, d.io, low, deadline); err != nil {
		return err
	}
	if err := d.poll(ctx, deadline, "core magic", func() (bool, error) {
		gpi, err := d.io.Read32(g.FesMisterShellGpiOffset)
		if err != nil {
			return false, err
		}
		return gpi == g.FesMisterShellCoreMagic, nil
	}); err != nil {
		return err
	}
	return d.writeGPO(ctx, d.io, low|g.FesMisterShellGpCoreIdStrobeMask, deadline)
}

func (d *Driver) readWide(ctx context.Context, deadline time.Time) error {
	return d.poll(ctx, deadline, "core gp version", func() (bool, error) {
		gpi, err := d.io.Read32(g.FesMisterShellGpiOffset)
		if err != nil {
			return false, err
		}
		if gpi != g.FesMisterShellCoreMagic &&
			(gpi&g.FesMisterShellGpVersionMask)>>g.FesMisterShellGpVersionShift == g.FesMisterShellGpVersion {
			d.wide = gpi&g.FesMisterShellGpWideMask != 0
			return true, nil
		}
		return false, nil
	})
}

func (d *Driver) menuMask(ctx context.Context, deadline time.Time) (uint16, error) {
	reply, err := d.exchange(ctx, targetUserIO, []uint16{0x2e, 0}, deadline)
	if err != nil {
		return 0, err
	}
	return reply[1], nil
}

func (d *Driver) sendStatus(ctx context.Context, words [8]uint16, reset bool, trigger int, deadline time.Time) error {
	if reset {
		words[0] |= 1
	}
	if trigger >= 0 && trigger < 128 {
		words[trigger/16] |= 1 << (uint(trigger) % 16)
	}
	return d.exchangeNoReply(ctx, targetUserIO, append([]uint16{0x1e}, words[:]...), deadline)
}

func (d *Driver) status(ctx context.Context, words [8]uint16, reset bool, deadline time.Time) error {
	return d.sendStatus(ctx, words, reset, -1, deadline)
}

func (d *Driver) pulseStatus(ctx context.Context, bit int, deadline time.Time) error {
	err := d.sendStatus(ctx, d.statusWords, false, bit, deadline)
	cleared := d.sendStatus(ctx, d.statusWords, false, -1, deadline)
	if err != nil {
		return err
	}
	return cleared
}

func (d *Driver) exchange(ctx context.Context, target uint8, req []uint16, deadline time.Time) ([]uint16, error) {
	return d.transfer(ctx, target, req, true, false, deadline)
}

func (d *Driver) exchangeNoReply(ctx context.Context, target uint8, req []uint16, deadline time.Time) error {
	burst := d.minor >= 6 && target == targetFileIO && len(req) > 1 && req[0] == 0x54
	_, err := d.transfer(ctx, target, req, false, burst, deadline)
	return err
}

func (d *Driver) writeSectorBurst(ctx context.Context, req []uint16, deadline time.Time) error {
	burst := d.minor >= 11 && len(req) > 1
	_, err := d.transfer(ctx, targetUserIO, req, false, burst, deadline)
	return err
}

func (d *Driver) transfer(ctx context.Context, target uint8, req []uint16, wantReply, burst bool, deadline time.Time) ([]uint16, error) {
	if len(req) == 0 {
		return nil, fmt.Errorf("%w: empty GP request", ErrProtocol)
	}
	var selectMask uint32
	switch target {
	case targetFileIO:
		selectMask = g.FesMisterShellGpFileSelectMask
	case targetUserIO:
		selectMask = g.FesMisterShellGpUserSelectMask
	case targetOSD:
		selectMask = g.FesMisterShellGpOsdSelectMask
	default:
		return nil, fmt.Errorf("%w: unknown GP target %d", ErrProtocol, target)
	}
	var resp []uint16
	if wantReply {
		resp = make([]uint16, 0, len(req))
	}
	if err := withBatch(d.io, func(io IO) error {
		if d.minor >= 6 {
			st, err := io.Read32(g.FesMisterShellStatusOffset)
			if err != nil {
				return err
			}
			if st&g.FesMisterShellStatusFileBusy != 0 {
				return fmt.Errorf("%w: MiSTer shell file burst still pending", ErrProtocol)
			}
		}
		original := d.gpo
		selected := (original &^ ownedGpoMask) | selectMask
		err := d.writeGPO(ctx, io, selected, deadline)
		awaitAck := func(high bool) (uint32, error) {
			var observed uint32
			pollErr := d.poll(ctx, deadline, "gp ack", func() (bool, error) {
				v, rErr := io.Read32(g.FesMisterShellGpiOffset)
				if rErr != nil {
					return false, rErr
				}
				observed = v
				return (v&g.FesMisterShellGpAckMask != 0) == high, nil
			})
			return observed, pollErr
		}
		count := len(req)
		if burst {
			count = 1
		}
		for i := 0; err == nil && i < count; i++ {
			low := selected | uint32(req[i])
			err = d.writeGPO(ctx, io, low|g.FesMisterShellGpStrobeMask, deadline)
			var observed uint32
			if err == nil {
				observed, err = awaitAck(true)
			}
			if err == nil && wantReply {
				resp = append(resp, uint16(observed))
			}
			if err == nil {
				err = d.writeGPO(ctx, io, low, deadline)
			}
			if err == nil {
				_, err = awaitAck(false)
			}
		}
		if err == nil && burst {
			err = d.burstWords(ctx, io, req[1:], deadline)
		}
		// Deselect even after an error so the shell returns GP ownership to idle.
		deselectErr := d.writeGPO(ctx, io, original&^ownedGpoMask, deadline)
		if err != nil {
			return err
		}
		return deselectErr
	}); err != nil {
		return nil, err
	}
	return resp, nil
}

func (d *Driver) burstWords(ctx context.Context, io IO, words []uint16, deadline time.Time) error {
	waitStatus := func(bit uint32, set bool, phase string) error {
		return d.poll(ctx, deadline, phase, func() (bool, error) {
			st, err := io.Read32(g.FesMisterShellStatusOffset)
			if err != nil {
				return false, err
			}
			return (st&bit != 0) == set, nil
		})
	}
	bankMax := int(g.FesMisterShellFileBankWords)
	for at := 0; at < len(words); {
		if err := waitStatus(g.FesMisterShellStatusFileReady, true, "file bank ready"); err != nil {
			return err
		}
		n := len(words) - at
		if n > bankMax {
			n = bankMax
		}
		for i := 0; i < n; i += 2 {
			w := uint32(words[at+i])
			if i+1 < n {
				w |= uint32(words[at+i+1]) << 16
			}
			if err := io.Write32(g.FesMisterShellFileDataOffset, w); err != nil {
				return err
			}
		}
		if err := io.Write32(g.FesMisterShellFileCommitOffset, uint32(n)); err != nil {
			return err
		}
		at += n
	}
	if err := waitStatus(g.FesMisterShellStatusFileBusy, false, "file bank drain"); err != nil {
		return err
	}
	fault, err := io.Read32(g.FesMisterShellFaultOffset)
	if err != nil {
		return err
	}
	if fault&g.FesMisterShellFaultFile != 0 {
		return fmt.Errorf("%w: MiSTer shell refused file burst data", ErrProtocol)
	}
	return nil
}
