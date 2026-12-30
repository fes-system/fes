// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const (
	targetFileIO uint8 = 0
	targetUserIO uint8 = 1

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
	mu          sync.Mutex
	io          IO
	limits      computer.Limits
	minor       uint16
	gpo         uint32
	wide        bool
	config      string
	coreName    string
	joystick    []JoystickEntry
	options     []statusOption
	statusWords [8]uint16
	fileSent                  bool
	mediaProgress             func()
	running                   bool
	audioCapOverflowRemaining int
	display                   *Display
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
	d.joystick = JoystickMap(d.config)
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

// Quiesce clears CONTROL.RUN, holding the core in reset.
func (d *Driver) Quiesce(ctx context.Context) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	deadline := d.opDeadline(ctx, 0)
	return d.setRun(ctx, false, deadline)
}

// SetButtons maps FES gamepad bits (Up=0x1..R=0x800) to MiSTer joystick 0
// bits and sends UIO command 0x02.
func (d *Driver) SetButtons(ctx context.Context, mask uint16) error {
	return d.sendPad(ctx, 0, uint32(mask), nil)
}

// SetAnalog sends a complete pad snapshot to a shell declaring fes.gamepad.analog.
func (d *Driver) SetAnalog(ctx context.Context, port uint8, buttons uint16, axes [4]int16) error {
	if port > 1 {
		return computer.ErrArgument
	}
	mask := uint32(buttons)
	const pushed = 32767 / 2
	if axes[3] <= -pushed {
		mask |= 1 << 16
	}
	if axes[2] >= pushed {
		mask |= 1 << 17
	}
	if axes[3] >= pushed {
		mask |= 1 << 18
	}
	if axes[2] <= -pushed {
		mask |= 1 << 19
	}
	return d.sendPad(ctx, port, mask, &axes)
}

// Mirror the Linux N64 octagon, with corners at (85,0) and (69,69).
func n64Stick(x, y int16) (int8, int8) {
	a, b := math.Abs(float64(x)), math.Abs(float64(y))
	if a+b == 0 {
		return 0, 0
	}
	scale := min(math.Hypot(a, b)/32767, 1) * 85 / (max(a, b) + (16.0/69)*min(a, b))
	return int8(math.Round(float64(x) * scale)), int8(math.Round(float64(y) * scale))
}

func (d *Driver) sendPad(ctx context.Context, port uint8, mask uint32, axes *[4]int16) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var joystick uint32
	for _, entry := range d.joystick {
		if mask&entry.PadBit != 0 {
			joystick |= entry.CoreBit
		}
	}
	deadline := d.opDeadline(ctx, 0)
	_, err := d.exchange(ctx, targetUserIO, []uint16{0x02 + uint16(port), uint16(joystick), uint16(joystick >> 16)}, deadline)
	if axes != nil && err == nil {
		for i, op := range []uint16{0x1a, 0x3d} {
			x, y := axes[i*2], axes[i*2+1]
			u, v := int8(x/258), int8(y/258)
			if i == 0 && strings.EqualFold(d.coreName, "N64") {
				u, v = n64Stick(x, y)
			}
			if _, err = d.exchange(ctx, targetUserIO, []uint16{op, uint16(port), uint16(uint8(u)) | uint16(uint8(v))<<8}, deadline); err != nil {
				break
			}
		}
	}
	return err
}

// SetMediaProgress installs a watchdog heartbeat for completed FileIO chunks.
// The callback runs under the driver lock and must not call the driver.
func (d *Driver) SetMediaProgress(progress func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.mediaProgress = progress
}

// LoadMedia sends bytes to the core's first visible file slot using MiSTer File
// I/O (0x55/0x56/0x53/0x54/0x53), matching Main_MiSTer and Linux De25MisterShellCoreDriver.
func (d *Driver) LoadMedia(ctx context.Context, data []byte) error {
	cartridge, err := ParseCartridge(data, strings.EqualFold(d.CoreName(), "NEOGEO"))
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
	if strings.EqualFold(d.coreName, "NEOGEO") {
		return d.loadNeoGeo(ctx, cartridge, resolve, deadline)
	}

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
	return d.download(ctx, entry, len(data), deadline, func(start, end int) []byte { return data[start:end] })
}

// download keeps each slot selected across its data blocks. The reader can
// transform one block at a time without allocating another ROM-sized buffer.
func (d *Driver) download(ctx context.Context, entry FileEntry, size int, deadline time.Time, block func(int, int) []byte) error {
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
	for start := 0; sendErr == nil && start < size; start += mediaChunkBytes {
		data := block(start, min(start+mediaChunkBytes, size))
		words = append(words[:0], 0x54)
		for offset := 0; offset < len(data); {
			w := uint16(data[offset])
			offset++
			if d.wide && offset < len(data) {
				w |= uint16(data[offset]) << 8
				offset++
			}
			words = append(words, w)
		}
		if sendErr = ctx.Err(); sendErr != nil {
			break
		}
		if !d.limits.Now().Before(deadline) {
			sendErr = fmt.Errorf("%w: FileIO transfer deadline", computer.ErrLimit)
			break
		}
		_, sendErr = d.exchange(ctx, targetFileIO, words, deadline)
		if sendErr == nil && d.mediaProgress != nil {
			d.mediaProgress()
			// Give the network worker a turn between completed GP batches.
			d.limits.Yield()
		}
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
	// GP usually acknowledges immediately. Only sample the clock for a
	// pending poll. FileIO also checks the overall deadline at each block.
	var last time.Time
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
		if !last.IsZero() && now.Before(last) {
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

func (d *Driver) status(ctx context.Context, words [8]uint16, reset bool, deadline time.Time) error {
	if reset {
		words[0] |= 1
	}
	_, err := d.exchange(ctx, targetUserIO, append([]uint16{0x1e}, words[:]...), deadline)
	return err
}

func (d *Driver) exchange(ctx context.Context, target uint8, req []uint16, deadline time.Time) ([]uint16, error) {
	if len(req) == 0 {
		return nil, fmt.Errorf("%w: empty GP request", ErrProtocol)
	}
	var selectMask uint32
	switch target {
	case targetFileIO:
		selectMask = g.FesMisterShellGpFileSelectMask
	case targetUserIO:
		selectMask = g.FesMisterShellGpUserSelectMask
	default:
		return nil, fmt.Errorf("%w: unknown GP target %d", ErrProtocol, target)
	}
	// FileIO is write-only. Check both ACK edges but avoid a second
	// cartridge worth of short-lived reply buffers.
	var resp []uint16
	if target != targetFileIO {
		resp = make([]uint16, 0, len(req))
	}
	if err := withBatch(d.io, func(io IO) error {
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
		for i := 0; err == nil && i < len(req); i++ {
			low := selected | uint32(req[i])
			err = d.writeGPO(ctx, io, low|g.FesMisterShellGpStrobeMask, deadline)
			var observed uint32
			if err == nil {
				observed, err = awaitAck(true)
			}
			if err == nil {
				if target != targetFileIO {
					resp = append(resp, uint16(observed))
				}
				err = d.writeGPO(ctx, io, low, deadline)
			}
			if err == nil {
				_, err = awaitAck(false)
			}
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
