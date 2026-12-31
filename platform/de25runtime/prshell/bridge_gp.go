// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	rag "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/generated"
	"github.com/fes-system/fes/sources/software/corepackage"
)

// ErrWatchdogNotRunning is returned by optional firmware watchdog kick hooks
// when the platform watchdog supervisor is inactive.
var ErrWatchdogNotRunning = errors.New("prshell: watchdog not running")

const (
	// PR bridge mailbox register offsets at fes_pr_bridge.computer (0x10300).
	bridgeComputerGpoOffset    uint32 = 0x00
	bridgeComputerGpiOffset    uint32 = 0x04
	bridgeComputerStatusOffset uint32 = 0x08

	bridgeStatusNotFrozen  uint32 = 0x01
	bridgeStatusMask       uint32 = 0x07
	gpResponseVariableMask uint32 = cg.FesComputerAckMask | cg.FesComputerErrorMask | cg.FesComputerResponseMask
	gpResponseFixedMask    uint32 = ^gpResponseVariableMask

	supportedAbiMajor uint16 = 1
	gpDefaultTimeout         = 2 * time.Second
)

// BridgeMMIO reads and writes the 32-bit CSRs of fes_pr_bridge.computer (0x10300).
type BridgeMMIO interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

// firmwareBatcher brackets a bounded data burst with the platform mapping guard.
type firmwareBatcher interface {
	WithFirmwareBatch(func(BridgeMMIO) error) error
}

// LoadFirmware probes the live upload endpoint and commits the supplied ROM
// while the persona is held in reset. An unsupported endpoint needs no ROM.
func (g *BridgeGP) LoadFirmware(ctx context.Context, image []byte) error {
	return g.loadFirmware(ctx, image, nil)
}

// loadFirmware retains the caller deadline and the per-exchange timeout.
func (g *BridgeGP) loadFirmware(ctx context.Context, image []byte, progress func(string, int)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	exchange := func(op, index uint8, arg uint16) (uint16, error) {
		return g.Exchange(ctx, op, index, arg)
	}
	kickLogged := false
	kick := func() {
		if g.kick != nil {
			if err := g.kick(); err != nil && !errors.Is(err, ErrWatchdogNotRunning) && !kickLogged {
				fmt.Printf("FES_NATIVE_PR_SHELL_FIRMWARE watchdog_kick_error=%q\n", err)
				kickLogged = true
			}
		}
	}
	mark := func(step string, off int) {
		if progress != nil {
			progress(step, off)
		}
	}
	info := func() (uint32, uint16, uint32, error) {
		var words [5]uint16
		for i := range words {
			w, err := exchange(uint8(cg.FesFirmwareUploadOpcodeInfo), uint8(i), 0)
			if err != nil {
				if i != 0 {
					w = 0
				}
				return 0, w, 0, err
			}
			words[i] = w
		}
		return uint32(words[cg.FesFirmwareUploadInfoBytesLow]) | uint32(words[cg.FesFirmwareUploadInfoBytesHigh])<<16, words[cg.FesFirmwareUploadInfoState], uint32(words[cg.FesFirmwareUploadInfoReceivedLow]) | uint32(words[cg.FesFirmwareUploadInfoReceivedHigh])<<16, nil
	}
	mark("probe", 0)
	size, state, received, err := info()
	if err != nil {
		if uint32(state) == cg.FesComputerErrorInvalidOpcode && !g.Poisoned() {
			if len(image) != 0 {
				return fmt.Errorf("%w: persona does not accept firmware", ErrInvalidRequest)
			}
			return nil
		}
		return fmt.Errorf("firmware probe: %w", err)
	}
	if size == 0 || size > cg.FesFirmwareUploadMaxBytes {
		return fmt.Errorf("%w: invalid firmware endpoint size %d", ErrCoreMismatch, size)
	}
	if len(image) == 0 {
		return fmt.Errorf("%w: persona requires firmware_path", ErrInvalidRequest)
	}
	if uint32(len(image)) != size {
		return fmt.Errorf("%w: firmware size %d differs from endpoint size %d", ErrCoreMismatch, len(image), size)
	}
	if uint32(state) == cg.FesFirmwareUploadStateReady && received == size {
		mark("ready", len(image))
		return nil
	}
	crc := crc32.ChecksumIEEE(image)
	mark("begin", 0)
	for i, word := range [...]uint16{uint16(size), uint16(size >> 16), uint16(crc), uint16(crc >> 16)} {
		if _, err := exchange(uint8(cg.FesFirmwareUploadOpcodeBegin), uint8(i), word); err != nil {
			return fmt.Errorf("firmware begin: %w", err)
		}
	}
	for base := 0; base < len(image); base += 512 {
		kick()
		if err := g.uploadStatus(ctx); err != nil {
			return fmt.Errorf("firmware chunk status: %w", err)
		}
		if base%(16*1024) == 0 {
			mark("data", base)
		}
		end := min(base+512, len(image))
		send := func(port BridgeMMIO) error {
			for i := base; i < end; i += 2 {
				word := uint16(image[i])
				if i+1 < len(image) {
					word |= uint16(image[i+1]) << 8
				}
				if _, err := g.exchangeLocked(ctx, uint8(cg.FesFirmwareUploadOpcodeData), uint8(i/2), word, true, port); err != nil {
					return fmt.Errorf("firmware data offset %d: %w", i, err)
				}
			}
			return nil
		}
		g.mu.Lock()
		if batch, ok := g.io.(firmwareBatcher); ok {
			if err := batch.WithFirmwareBatch(send); err != nil {
				g.poisoned = true
				g.mu.Unlock()
				return fmt.Errorf("firmware batch: %w", err)
			}
		} else if err := send(g.io); err != nil {
			g.mu.Unlock()
			return err
		}
		g.mu.Unlock()

		if err := g.uploadStatus(ctx); err != nil {
			return fmt.Errorf("firmware chunk status: %w", err)
		}
		g.yield()
	}
	mark("commit", len(image))
	if _, err := exchange(uint8(cg.FesFirmwareUploadOpcodeCommit), 0, 0); err != nil {
		return fmt.Errorf("firmware commit: %w", err)
	}
	sizeAfter, state, received, err := info()
	if err != nil {
		return fmt.Errorf("firmware verification: %w", err)
	}
	if sizeAfter != size || uint32(state) != cg.FesFirmwareUploadStateReady || received != size {
		return errors.New("firmware not ready after commit")
	}
	mark("ready", len(image))
	return nil
}

// BridgeGPConfig configures a BridgeGP transport over fes_pr_bridge.computer.
type BridgeGPConfig struct {
	IO      BridgeMMIO
	Now     func() time.Time
	Yield   func()
	Timeout time.Duration
}

// BridgeGP implements the fes_pr_bridge GP GPO/GPI handshake and persona identity discovery.
type BridgeGP struct {
	mu           sync.Mutex
	io           BridgeMMIO
	now          func() time.Time
	yield        func()
	timeout      time.Duration
	poisoned     bool
	kick         func() error
	lastKeyboard              [9]uint16
	hasKeyboard               bool
	audioCapOverflowRemaining int
	keyEvents                 computer.KeyboardEvents
}

// NewBridgeGP constructs a fail-closed GP mailbox client over fes_pr_bridge.computer.
func NewBridgeGP(cfg BridgeGPConfig) (*BridgeGP, error) {
	if cfg.IO == nil {
		return nil, fmt.Errorf("%w: missing fes_pr_bridge MMIO", ErrInvalidRequest)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	yield := cfg.Yield
	if yield == nil {
		yield = func() { time.Sleep(defaultPrPollInterval) }
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = gpDefaultTimeout
	}
	return &BridgeGP{
		io:      cfg.IO,
		now:     now,
		yield:   yield,
		timeout: timeout,
	}, nil
}

// BeginSession clears host session tracking for a newly resumed PR persona.
func (g *BridgeGP) BeginSession() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.poisoned = false
	g.lastKeyboard = [9]uint16{}
	g.hasKeyboard = false
	g.keyEvents.Reset()
	g.mu.Unlock()
}

// Poisoned reports whether the last GP exchange ended in an uncertain state.
func (g *BridgeGP) Poisoned() bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.poisoned
}

func (g *BridgeGP) checkStatusIO(ctx context.Context, lastTime *time.Time, start time.Time, port BridgeMMIO) error {
	if err := g.timely(ctx, lastTime, start); err != nil {
		return err
	}
	v, err := port.Read32(bridgeComputerStatusOffset)
	if err != nil {
		return err
	}
	if err := g.timely(ctx, lastTime, start); err != nil {
		return err
	}
	if v&^bridgeStatusMask != 0 || v&bridgeStatusNotFrozen == 0 {
		return fmt.Errorf("prshell: PR bridge slot is frozen or status invalid (%#x)", v)
	}
	return nil
}

func (g *BridgeGP) timely(ctx context.Context, lastTime *time.Time, start time.Time) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	now := g.now()
	if now.Before(*lastTime) {
		return errors.New("prshell: GP clock moved backwards")
	}
	*lastTime = now
	if now.Sub(start) >= g.timeout {
		return errors.New("prshell: GP bridge exchange timed out")
	}
	return nil
}

// Exchange sends one GP command over fes_pr_bridge.computer (0x00 GPO / 0x04 GPI).
func (g *BridgeGP) Exchange(ctx context.Context, opcode, index uint8, argument uint16) (uint16, error) {
	return g.exchange(ctx, opcode, index, argument, false)
}

// uploadStatus fences each burst; an invalid slot makes its completed data ambiguous.
func (g *BridgeGP) uploadStatus(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.poisoned {
		return ErrPoisoned
	}
	start := g.now()
	last := start
	if err := g.checkStatusIO(ctx, &last, start, g.io); err != nil {
		g.poisoned = true
		return err
	}
	return nil
}

func (g *BridgeGP) exchange(ctx context.Context, opcode, index uint8, argument uint16, burst bool) (uint16, error) {
	if g == nil {
		return 0, fmt.Errorf("%w: nil BridgeGP", ErrInvalidRequest)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exchangeLocked(ctx, opcode, index, argument, burst, g.io)
}

func (g *BridgeGP) exchangeLocked(ctx context.Context, opcode, index uint8, argument uint16, burst bool, port BridgeMMIO) (uint16, error) {
	if g.poisoned {
		return 0, fmt.Errorf("%w: GP exchange state is ambiguous", ErrPoisoned)
	}
	g.poisoned = true
	start := g.now()
	lastTime := start

	if !burst {
		if err := g.checkStatusIO(ctx, &lastTime, start, port); err != nil {
			return 0, err
		}
	}
	prev, err := port.Read32(bridgeComputerGpiOffset)
	if err != nil {
		return 0, err
	}
	if err := g.timely(ctx, &lastTime, start); err != nil {
		return 0, err
	}
	if prev&gpResponseFixedMask != cg.FesComputerSignature {
		return 0, fmt.Errorf("prshell: invalid GP response signature (%#x)", prev)
	}

	toggle := (prev & cg.FesComputerAckMask) == 0
	var reqMask uint32
	if toggle {
		reqMask = cg.FesComputerRequestMask
	}
	word := reqMask | uint32(opcode)<<24 | uint32(index)<<16 | uint32(argument)

	if err := port.Write32(bridgeComputerGpoOffset, word); err != nil {
		return 0, err
	}
	if err := g.timely(ctx, &lastTime, start); err != nil {
		return 0, err
	}
	held, err := port.Read32(bridgeComputerGpoOffset)
	if err != nil {
		return 0, err
	}
	if err := g.timely(ctx, &lastTime, start); err != nil {
		return 0, err
	}
	if held != word {
		return 0, errors.New("prshell: submitted GP command word changed before ACK")
	}

	var confirmed uint32
	for polls := 0; ; polls++ {
		if !burst || polls%64 == 63 {
			if err := g.checkStatusIO(ctx, &lastTime, start, port); err != nil {
				return 0, err
			}
		}
		obs, err := port.Read32(bridgeComputerGpiOffset)
		if err != nil {
			return 0, err
		}
		if err := g.timely(ctx, &lastTime, start); err != nil {
			return 0, err
		}
		if obs&gpResponseFixedMask != cg.FesComputerSignature {
			return 0, fmt.Errorf("prshell: invalid GP response signature (%#x)", obs)
		}
		if ((obs & cg.FesComputerAckMask) != 0) != toggle {
			if !burst {
				g.yield()
			} else if polls%64 == 63 {
				runtime.Gosched()
			}
			continue
		}
		// Double-read confirmation to prevent torn GPI observation.
		obs2, err := port.Read32(bridgeComputerGpiOffset)
		if err != nil {
			return 0, err
		}
		if err := g.timely(ctx, &lastTime, start); err != nil {
			return 0, err
		}
		if obs2 != obs {
			if !burst {
				g.yield()
			} else if polls%64 == 63 {
				runtime.Gosched()
			}
			continue
		}
		confirmed = obs2
		break
	}

	if !burst {
		if err := g.checkStatusIO(ctx, &lastTime, start, port); err != nil {
			return 0, err
		}
	}
	held, err = port.Read32(bridgeComputerGpoOffset)
	if err != nil {
		return 0, err
	}
	if held != word {
		return 0, errors.New("prshell: completed GP command word changed")
	}

	resp := uint16(confirmed & cg.FesComputerResponseMask)
	if confirmed&cg.FesComputerErrorMask != 0 {
		if uint32(resp) < cg.FesComputerErrorInvalidOpcode || uint32(resp) > cg.FesComputerErrorInvalidState {
			return 0, fmt.Errorf("prshell: unknown GP rejection code %d", resp)
		}
		g.poisoned = false
		return resp, fmt.Errorf("prshell: GP command rejected with code %d", resp)
	}
	g.poisoned = false
	return resp, nil
}

// HoldReset asserts execution reset on the running PR persona core.
func (g *BridgeGP) HoldReset(ctx context.Context) error {
	_, err := g.Exchange(ctx, uint8(cg.FesComputerOpcodeExecution), uint8(cg.FesComputerControlIndex), uint16(cg.FesComputerExecutionHoldReset))
	return err
}

// Release releases execution reset on the running PR persona core.
func (g *BridgeGP) Release(ctx context.Context) error {
	_, err := g.Exchange(ctx, uint8(cg.FesComputerOpcodeExecution), uint8(cg.FesComputerControlIndex), uint16(cg.FesComputerExecutionRelease))
	return err
}

// SetWallClock pushes the 16-bit packed local RTC words to a wall-clock-capable core.
func (g *BridgeGP) SetWallClock(ctx context.Context, local time.Time) error {
	t := local
	y, m, d := t.Date()
	if t.IsZero() || (y < 2026 || (y == 2026 && (m < time.January || d < 1))) {
		t = WallClockFloor
	}
	year := t.Year()
	if year < int(cg.FesComputerWallClockMinYear) || year > int(cg.FesComputerWallClockMaxYear) {
		return fmt.Errorf("%w: wall-clock year %d out of range", ErrInvalidRequest, year)
	}
	sec := t.Second()
	if sec > 59 {
		sec = 59
	}
	words := [4]uint16{
		uint16(year),
		uint16(int(t.Month()) | (t.Day() << 8)),
		uint16(t.Hour() | (t.Minute() << 8)),
		uint16(sec | ((int(t.Weekday()) + 1) << 8)),
	}
	for i, w := range words {
		if _, err := g.Exchange(ctx, uint8(cg.FesComputerOpcodeWallClock), uint8(i), w); err != nil {
			return err
		}
	}
	return nil
}

func validateComputerKeyboardRows(rows [9]uint16) error {
	if uint32(rows[0])&cg.FesComputerKeyboardReservedRow0Mask != 0 ||
		uint32(rows[cg.FesComputerKeyboardModifierRow])&^cg.FesComputerKeyboardModifierMask != 0 {
		return fmt.Errorf("%w: invalid keyboard HID row bits", ErrInvalidRequest)
	}
	return nil
}

// KeyboardHID sends changed rows of the 9-row USB HID bitmap via FesComputerOpcodeKeyboardHid.
func (g *BridgeGP) KeyboardHID(ctx context.Context, rows [9]uint16) error {
	if err := validateComputerKeyboardRows(rows); err != nil {
		return err
	}
	dirty := !g.hasKeyboard
	if !dirty {
		for i, row := range rows {
			if row != g.lastKeyboard[i] {
				dirty = true
				break
			}
		}
	}
	if !dirty {
		return nil
	}
	for i, row := range rows {
		if g.hasKeyboard && row == g.lastKeyboard[i] {
			continue
		}
		if _, err := g.Exchange(ctx, uint8(cg.FesComputerOpcodeKeyboardHid), uint8(i), row); err != nil {
			return err
		}
	}
	g.lastKeyboard = rows
	g.hasKeyboard = true
	return nil
}

// KeyboardEvents updates the desired key snapshot for fes.keyboard.events and
// immediately runs one service pass.
func (g *BridgeGP) KeyboardEvents(ctx context.Context, rows [9]uint16) error {
	if err := validateComputerKeyboardRows(rows); err != nil {
		return err
	}
	g.keyEvents.SetDesired(rows)
	return g.keyEvents.Service(func(opcode, index uint32, argument uint16) (uint16, error) {
		return g.Exchange(ctx, uint8(opcode), uint8(index), argument)
	})
}

// ServiceKeyboard flushes pending fes.keyboard.events transitions and settles queued counts.
func (g *BridgeGP) ServiceKeyboard(ctx context.Context) (bool, error) {
	if !g.keyEvents.Pending() {
		return false, nil
	}
	err := g.keyEvents.Service(func(opcode, index uint32, argument uint16) (uint16, error) {
		return g.Exchange(ctx, uint8(opcode), uint8(index), argument)
	})
	if err != nil {
		return false, err
	}
	return g.keyEvents.Pending(), nil
}

// NeutralizeSimpleComputerKeyboard writes the active-low neutral 5-bit mask (0x1f)
// to all 8 rows of fes.simple-computer.
func (g *BridgeGP) NeutralizeSimpleComputerKeyboard(ctx context.Context) error {
	for row := uint8(0); row < uint8(rag.FesSimpleComputerKeyboardRowCount); row++ {
		if _, err := g.Exchange(ctx, uint8(rag.FesSimpleComputerOpcodeKeyboard), row, uint16(rag.FesSimpleComputerKeyboardNeutralRow)); err != nil {
			return err
		}
	}
	return nil
}

// ControllerButtons updates one fes.computer controller port bitmask.
func (g *BridgeGP) ControllerButtons(ctx context.Context, port uint8, mask uint16) error {
	if uint32(port) >= cg.FesComputerControllerPortCount ||
		uint32(mask)&^cg.FesComputerControllerButtonMask != 0 {
		return fmt.Errorf("%w: invalid controller port %d or buttons %#x", ErrInvalidRequest, port, mask)
	}
	_, err := g.Exchange(ctx, uint8(cg.FesComputerOpcodeControllerButtons), port, mask)
	return err
}

// ApplicationControllerButtons updates one fes.application multi-port controller bitmask.
func (g *BridgeGP) ApplicationControllerButtons(ctx context.Context, port uint8, mask uint16) error {
	if uint32(port) >= rag.FesApplicationControllerPortCount ||
		uint32(mask)&^rag.FesApplicationControllerButtonMask != 0 {
		return fmt.Errorf("%w: invalid application controller port %d or buttons %#x", ErrInvalidRequest, port, mask)
	}
	_, err := g.Exchange(ctx, uint8(rag.FesApplicationOpcodeControllerButtons), port, mask)
	return err
}

// SinglePadButtons updates the single-port button word (opcode 0x3, 8-bit mask)
// used by fes.simple-game and fes.application.
func (g *BridgeGP) SinglePadButtons(ctx context.Context, mask uint16) error {
	_, err := g.Exchange(ctx, uint8(rag.FesGpOpcodeButtons), 0, mask&uint16(rag.FesGpButtonMask))
	return err
}

// MouseRelative submits one signed 8-bit relative motion and button update.
func (g *BridgeGP) MouseRelative(ctx context.Context, dx, dy int8, buttons uint8) error {
	if uint32(buttons)&^cg.FesComputerMouseButtonMask != 0 {
		return fmt.Errorf("%w: invalid mouse buttons %#x", ErrInvalidRequest, buttons)
	}
	arg := uint16(uint8(dx)) | uint16(uint8(dy))<<8
	_, err := g.Exchange(ctx, uint8(cg.FesComputerOpcodeMouseRelative), buttons, arg)
	return err
}

type capInterfaceSpec struct {
	mask  uint32
	id    string
	major uint16
	minor uint16
}

func appendInterfacesFromCaps(caps uint32, table []capInterfaceSpec, out []corepackage.Interface) []corepackage.Interface {
	for _, row := range table {
		if caps&row.mask != 0 {
			out = append(out, corepackage.Interface{
				ID:       row.id,
				Major:    int64(row.major),
				Minor:    int64(row.minor),
				Required: true,
			})
		}
	}
	return out
}

func personaSystemName(p Persona) string {
	switch p.CoreID {
	case "fes.zx81":
		return "zx81"
	case "fes.pc386":
		return "pc386"
	case "fes.pong":
		return "pong"
	case "fes.riscv":
		return "riscv"
	case "fes.atari-st":
		return "atari-st"
	case "fes.pc286":
		return "pc286"
	case "fes.sg1000":
		return "sg1000"
	case "fes.sms":
		return "sms"
	default:
		return p.ID
	}
}

// DiscoverPersona validates the running PR persona's GP identity words, checks
// its FES GP build ID against p.HardwareID, verifies fes.memory.hps-ddr against
// windowOpen, and returns the synthesized CoreDescriptor and 32-bit capabilities.
func DiscoverPersona(ctx context.Context, gp *BridgeGP, p Persona, windowOpen bool) (corepackage.Descriptor, uint32, error) {
	if gp == nil {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: missing BridgeGP", ErrInvalidRequest)
	}
	gp.BeginSession()
	words := make([]uint16, cg.FesComputerIdentityWordCount)
	for i := uint8(0); i < uint8(cg.FesComputerIdentityWordCount); i++ {
		w, err := gp.Exchange(ctx, uint8(cg.FesComputerOpcodeIdentity), i, 0)
		if err != nil {
			return corepackage.Descriptor{}, 0, err
		}
		words[i] = w
	}
	if uint32(words[cg.FesComputerIdentityMagic0Index]) != cg.FesComputerIdentityMagic0 ||
		uint32(words[cg.FesComputerIdentityMagic1Index]) != cg.FesComputerIdentityMagic1 {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: PR persona GP identity magic differs", ErrCoreMismatch)
	}
	if uint32(words[cg.FesComputerIdentityTransportMajorIndex]) != cg.FesComputerTransportMajor ||
		uint32(words[cg.FesComputerIdentityTransportMinorIndex]) != cg.FesComputerTransportMinor {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: PR persona GP transport version unsupported", ErrCoreMismatch)
	}
	abiTag := words[cg.FesComputerIdentityAbiTagIndex]
	abiMajor := words[cg.FesComputerIdentityAbiMajorIndex]
	abiMinor := words[cg.FesComputerIdentityAbiMinorIndex]
	if abiMajor != supportedAbiMajor {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: PR persona GP ABI major %d unsupported", ErrCoreMismatch, abiMajor)
	}

	var abiID string
	switch abiTag {
	case rag.FesGpABITag:
		abiID = rag.FesGpABIID
	case rag.FesSimpleComputerABITag:
		abiID = rag.FesSimpleComputerABIID
	case rag.FesApplicationABITag:
		abiID = rag.FesApplicationABIID
	case cg.FesComputerABITag:
		abiID = cg.FesComputerABIID
	default:
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: unknown PR persona GP ABI tag %d", ErrCoreMismatch, abiTag)
	}

	var rawBuild [16]byte
	for i := 0; i < 8; i++ {
		w := words[int(cg.FesComputerIdentityBuildIDStartIndex)+i]
		rawBuild[i*2] = byte(w)
		rawBuild[i*2+1] = byte(w >> 8)
	}
	observedBuildID := hex.EncodeToString(rawBuild[:])
	expectedBuildID := fmt.Sprintf("000000000000000000000000%08x", p.HardwareID)
	if observedBuildID != expectedBuildID {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: PR persona build ID %s != expected %s", ErrCoreMismatch, observedBuildID, expectedBuildID)
	}

	caps := uint32(words[cg.FesComputerIdentityCapabilitiesIndex])
	if abiTag == cg.FesComputerABITag && abiMinor >= 1 {
		hi, err := gp.Exchange(ctx, uint8(cg.FesComputerOpcodeIdentity), uint8(cg.FesComputerIdentityCapabilitiesHighIndex), 0)
		if err != nil {
			return corepackage.Descriptor{}, 0, err
		}
		caps |= uint32(hi) << 16
	}

	wantsCapture := p.Capture != ""
	requiresWindow := (abiTag == cg.FesComputerABITag && caps&cg.FesComputerCapabilityMemoryHpsDdr != 0) ||
		(abiTag == rag.FesApplicationABITag && caps&rag.FesApplicationCapabilityMemoryHpsDdr != 0) ||
		(abiTag == rag.FesSimpleComputerABITag && caps&rag.FesSimpleComputerCapabilityMemoryHpsDdr != 0)
	if requiresWindow && !windowOpen {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: persona %q declares fes.memory.hps-ddr without an open HPS DDR window", ErrInvalidRequest, p.ID)
	}
	if wantsCapture && !windowOpen {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: capture persona %q requires an open HPS DDR window", ErrInvalidRequest, p.ID)
	}
	if wantsCapture && abiTag != rag.FesGpABITag && !requiresWindow {
		return corepackage.Descriptor{}, 0, fmt.Errorf("%w: capture persona %q missing HPS DDR memory capability", ErrInvalidRequest, p.ID)
	}

	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:      p.CoreID,
			Name:    p.ID,
			System:  personaSystemName(p),
			Version: "0.1.0",
		},
		Target: corepackage.Target{
			Platform:           platformName,
			Device:             deviceName,
			ProgrammingProfile: contractName,
		},
		Payload: corepackage.Payload{
			File:   "core.rbf",
			Size:   int64(p.Size),
			SHA256: p.SHA256,
		},
		ABI: corepackage.Contract{
			ID:    abiID,
			Major: int64(abiMajor),
			Minor: int64(abiMinor),
		},
		Build: corepackage.Build{
			ID:           observedBuildID,
			Repository:   "https://github.com/fes-system/fes",
			Revision:     "0000000000000000000000000000000000000000",
			RecipeSHA256: "0000000000000000000000000000000000000000000000000000000000000000",
			Toolchain:    contractName,
		},
	}

	switch abiTag {
	case cg.FesComputerABITag:
		desc.Interfaces = appendInterfacesFromCaps(caps, []capInterfaceSpec{
			{cg.FesComputerCapabilityVideoFixed720p60, cg.FesComputerInterfaceVideoFixed720p60ID, cg.FesComputerInterfaceVideoFixed720p60Major, cg.FesComputerInterfaceVideoFixed720p60Minor},
			{cg.FesComputerCapabilityKeyboardHid, cg.FesComputerInterfaceKeyboardHidID, cg.FesComputerInterfaceKeyboardHidMajor, cg.FesComputerInterfaceKeyboardHidMinor},
			{cg.FesComputerCapabilityGamepadPorts, cg.FesComputerInterfaceGamepadPortsID, cg.FesComputerInterfaceGamepadPortsMajor, cg.FesComputerInterfaceGamepadPortsMinor},
			{cg.FesComputerCapabilityAudioPcmS16Stereo48k, cg.FesComputerInterfaceAudioPcmS16Stereo48kID, cg.FesComputerInterfaceAudioPcmS16Stereo48kMajor, cg.FesComputerInterfaceAudioPcmS16Stereo48kMinor},
			{cg.FesComputerCapabilityMediaApple2Floppy, cg.FesComputerInterfaceMediaApple2FloppyID, cg.FesComputerInterfaceMediaApple2FloppyMajor, cg.FesComputerInterfaceMediaApple2FloppyMinor},
			{cg.FesComputerCapabilityMediaSpectrumTape, cg.FesComputerInterfaceMediaSpectrumTapeID, cg.FesComputerInterfaceMediaSpectrumTapeMajor, cg.FesComputerInterfaceMediaSpectrumTapeMinor},
			{cg.FesComputerCapabilityMediaC64DiskWrite, cg.FesComputerInterfaceMediaC64DiskWriteID, cg.FesComputerInterfaceMediaC64DiskWriteMajor, cg.FesComputerInterfaceMediaC64DiskWriteMinor},
			{cg.FesComputerCapabilityMediaC64Tape, cg.FesComputerInterfaceMediaC64TapeID, cg.FesComputerInterfaceMediaC64TapeMajor, cg.FesComputerInterfaceMediaC64TapeMinor},
			{cg.FesComputerCapabilityMediaC64Disk, cg.FesComputerInterfaceMediaC64DiskID, cg.FesComputerInterfaceMediaC64DiskMajor, cg.FesComputerInterfaceMediaC64DiskMinor},
			{cg.FesComputerCapabilityMediaAtariStFloppy, cg.FesComputerInterfaceMediaAtariStFloppyID, cg.FesComputerInterfaceMediaAtariStFloppyMajor, cg.FesComputerInterfaceMediaAtariStFloppyMinor},
			{cg.FesComputerCapabilityMouseRelative, cg.FesComputerInterfaceMouseRelativeID, cg.FesComputerInterfaceMouseRelativeMajor, cg.FesComputerInterfaceMouseRelativeMinor},
			{cg.FesComputerCapabilityMediaAtariStFloppyWrite, cg.FesComputerInterfaceMediaAtariStFloppyWriteID, cg.FesComputerInterfaceMediaAtariStFloppyWriteMajor, cg.FesComputerInterfaceMediaAtariStFloppyWriteMinor},
			{cg.FesComputerCapabilityMediaAtariStFloppyGeometry, cg.FesComputerInterfaceMediaAtariStFloppyGeometryID, cg.FesComputerInterfaceMediaAtariStFloppyGeometryMajor, cg.FesComputerInterfaceMediaAtariStFloppyGeometryMinor},
			{cg.FesComputerCapabilityMediaZx81Tape, cg.FesComputerInterfaceMediaZx81TapeID, cg.FesComputerInterfaceMediaZx81TapeMajor, cg.FesComputerInterfaceMediaZx81TapeMinor},
			{cg.FesComputerCapabilityMemoryHpsDdr, cg.FesComputerInterfaceMemoryHpsDdrID, cg.FesComputerInterfaceMemoryHpsDdrMajor, cg.FesComputerInterfaceMemoryHpsDdrMinor},
			{cg.FesComputerCapabilityMediaZx81TapeWrite, cg.FesComputerInterfaceMediaZx81TapeWriteID, cg.FesComputerInterfaceMediaZx81TapeWriteMajor, cg.FesComputerInterfaceMediaZx81TapeWriteMinor},
			{cg.FesComputerCapabilityMediaSpectrumDisk, cg.FesComputerInterfaceMediaSpectrumDiskID, cg.FesComputerInterfaceMediaSpectrumDiskMajor, cg.FesComputerInterfaceMediaSpectrumDiskMinor},
			{cg.FesComputerCapabilityMediaAtaDisk, cg.FesComputerInterfaceMediaAtaDiskID, cg.FesComputerInterfaceMediaAtaDiskMajor, cg.FesComputerInterfaceMediaAtaDiskMinor},
			{cg.FesComputerCapabilityPersistenceWords, cg.FesComputerInterfacePersistenceWordsID, cg.FesComputerInterfacePersistenceWordsMajor, cg.FesComputerInterfacePersistenceWordsMinor},
			{cg.FesComputerCapabilityRtcWallClock, cg.FesComputerInterfaceRtcWallClockID, cg.FesComputerInterfaceRtcWallClockMajor, cg.FesComputerInterfaceRtcWallClockMinor},
			{cg.FesComputerCapabilityPc386Machine, cg.FesComputerInterfacePc386MachineID, cg.FesComputerInterfacePc386MachineMajor, cg.FesComputerInterfacePc386MachineMinor},
			{cg.FesComputerCapabilityMediaPcxtFloppy, cg.FesComputerInterfaceMediaPcxtFloppyID, cg.FesComputerInterfaceMediaPcxtFloppyMajor, cg.FesComputerInterfaceMediaPcxtFloppyMinor},
			{cg.FesComputerCapabilityMediaPcxtFloppyWrite, cg.FesComputerInterfaceMediaPcxtFloppyWriteID, cg.FesComputerInterfaceMediaPcxtFloppyWriteMajor, cg.FesComputerInterfaceMediaPcxtFloppyWriteMinor},
			{cg.FesComputerCapabilityMediaPcFloppy, cg.FesComputerInterfaceMediaPcFloppyID, cg.FesComputerInterfaceMediaPcFloppyMajor, cg.FesComputerInterfaceMediaPcFloppyMinor},
			{cg.FesComputerCapabilityPcxtMachine, cg.FesComputerInterfacePcxtMachineID, cg.FesComputerInterfacePcxtMachineMajor, cg.FesComputerInterfacePcxtMachineMinor},
			{cg.FesComputerCapabilityKeyboardEvents, cg.FesComputerInterfaceKeyboardEventsID, cg.FesComputerInterfaceKeyboardEventsMajor, cg.FesComputerInterfaceKeyboardEventsMinor},
			{cg.FesComputerCapabilityMachineModel, cg.FesComputerInterfaceMachineModelID, cg.FesComputerInterfaceMachineModelMajor, cg.FesComputerInterfaceMachineModelMinor},
		}, desc.Interfaces)
		if caps&cg.FesComputerCapabilityMemoryHpsDdr != 0 {
			desc.Interfaces = append(desc.Interfaces, corepackage.Interface{ID: "fes.fabric.de25-hps-window", Major: 1, Minor: 0, Required: true})
		}
		if caps&cg.FesComputerCapabilityMediaAtaDisk != 0 {
			desc.Interfaces = append(desc.Interfaces, corepackage.Interface{ID: "fes.fabric.de25-ata-paged", Major: 1, Minor: 0, Required: true})
		}
	case rag.FesGpABITag:
		desc.Interfaces = appendInterfacesFromCaps(caps, []capInterfaceSpec{
			{rag.FesGpCapabilityGamepad, rag.FesGpInterfaceGamepadID, rag.FesGpInterfaceGamepadMajor, rag.FesGpInterfaceGamepadMinor},
			{rag.FesGpCapabilityVideoFixed720p60, rag.FesGpInterfaceVideoFixed720p60ID, rag.FesGpInterfaceVideoFixed720p60Major, rag.FesGpInterfaceVideoFixed720p60Minor},
			{rag.FesGpCapabilityPersistenceWords, rag.FesGpInterfacePersistenceWordsID, rag.FesGpInterfacePersistenceWordsMajor, rag.FesGpInterfacePersistenceWordsMinor},
			{rag.FesGpCapabilityPongProgress, rag.FesGpInterfacePongProgressID, rag.FesGpInterfacePongProgressMajor, rag.FesGpInterfacePongProgressMinor},
		}, desc.Interfaces)
	case rag.FesApplicationABITag:
		desc.Interfaces = appendInterfacesFromCaps(caps, []capInterfaceSpec{
			{rag.FesApplicationCapabilityGamepad, rag.FesApplicationInterfaceGamepadID, rag.FesApplicationInterfaceGamepadMajor, rag.FesApplicationInterfaceGamepadMinor},
			{rag.FesApplicationCapabilityVideoFixed720p60, rag.FesApplicationInterfaceVideoFixed720p60ID, rag.FesApplicationInterfaceVideoFixed720p60Major, rag.FesApplicationInterfaceVideoFixed720p60Minor},
			{rag.FesApplicationCapabilityMediaBlob, rag.FesApplicationInterfaceMediaBlobID, rag.FesApplicationInterfaceMediaBlobMajor, rag.FesApplicationInterfaceMediaBlobMinor},
			{rag.FesApplicationCapabilityMediaBlobStream, rag.FesApplicationInterfaceMediaBlobStreamID, rag.FesApplicationInterfaceMediaBlobStreamMajor, rag.FesApplicationInterfaceMediaBlobStreamMinor},
			{rag.FesApplicationCapabilityAudioPcmS16Stereo48k, rag.FesApplicationInterfaceAudioPcmS16Stereo48kID, rag.FesApplicationInterfaceAudioPcmS16Stereo48kMajor, rag.FesApplicationInterfaceAudioPcmS16Stereo48kMinor},
			{rag.FesApplicationCapabilityGamepadPorts, rag.FesApplicationInterfaceGamepadPortsID, rag.FesApplicationInterfaceGamepadPortsMajor, rag.FesApplicationInterfaceGamepadPortsMinor},
			{rag.FesApplicationCapabilityKeypadPorts, rag.FesApplicationInterfaceKeypadPortsID, rag.FesApplicationInterfaceKeypadPortsMajor, rag.FesApplicationInterfaceKeypadPortsMinor},
			{rag.FesApplicationCapabilityMemoryHpsDdr, rag.FesApplicationInterfaceMemoryHpsDdrID, rag.FesApplicationInterfaceMemoryHpsDdrMajor, rag.FesApplicationInterfaceMemoryHpsDdrMinor},
			{rag.FesApplicationCapabilityVideoMenuDisplay, rag.FesApplicationInterfaceVideoMenuDisplayID, rag.FesApplicationInterfaceVideoMenuDisplayMajor, rag.FesApplicationInterfaceVideoMenuDisplayMinor},
			{rag.FesApplicationCapabilityVideoMenuBlitter, rag.FesApplicationInterfaceVideoMenuBlitterID, rag.FesApplicationInterfaceVideoMenuBlitterMajor, rag.FesApplicationInterfaceVideoMenuBlitterMinor},
		}, desc.Interfaces)
	default:
		desc.Interfaces = appendInterfacesFromCaps(caps, []capInterfaceSpec{
			{rag.FesSimpleComputerCapabilityKeyboard, rag.FesSimpleComputerInterfaceKeyboardID, rag.FesSimpleComputerInterfaceKeyboardMajor, rag.FesSimpleComputerInterfaceKeyboardMinor},
			{rag.FesSimpleComputerCapabilityVideoFixed720p60, rag.FesSimpleComputerInterfaceVideoFixed720p60ID, rag.FesSimpleComputerInterfaceVideoFixed720p60Major, rag.FesSimpleComputerInterfaceVideoFixed720p60Minor},
			{rag.FesSimpleComputerCapabilityMediaBlob, rag.FesSimpleComputerInterfaceMediaBlobID, rag.FesSimpleComputerInterfaceMediaBlobMajor, rag.FesSimpleComputerInterfaceMediaBlobMinor},
			{rag.FesSimpleComputerCapabilityMediaBlobStream, rag.FesSimpleComputerInterfaceMediaBlobStreamID, rag.FesSimpleComputerInterfaceMediaBlobStreamMajor, rag.FesSimpleComputerInterfaceMediaBlobStreamMinor},
			{rag.FesSimpleComputerCapabilityAudioPcmS16Stereo48k, rag.FesSimpleComputerInterfaceAudioPcmS16Stereo48kID, rag.FesSimpleComputerInterfaceAudioPcmS16Stereo48kMajor, rag.FesSimpleComputerInterfaceAudioPcmS16Stereo48kMinor},
			{rag.FesSimpleComputerCapabilityMemoryHpsDdr, rag.FesSimpleComputerInterfaceMemoryHpsDdrID, rag.FesSimpleComputerInterfaceMemoryHpsDdrMajor, rag.FesSimpleComputerInterfaceMemoryHpsDdrMinor},
		}, desc.Interfaces)
	}
	if wantsCapture && abiTag == rag.FesGpABITag {
		desc.Interfaces = appendInterfaceUnique(desc.Interfaces, corepackage.Interface{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true})
	}
	if requiresWindow || wantsCapture {
		desc.Interfaces = appendInterfaceUnique(desc.Interfaces, corepackage.Interface{ID: "fes.fabric.de25-hps-window", Major: 1, Minor: 0, Required: true})
	}
	if wantsCapture {
		switch p.Capture {
		case "pc386-native":
			if abiTag != cg.FesComputerABITag || abiMajor != 1 || abiMinor != 1 || caps&cg.FesComputerCapabilityPc386Machine == 0 {
				return corepackage.Descriptor{}, 0, fmt.Errorf("%w: pc386-native capture persona %q requires fes.computer 1.1 with fes.pc386.machine", ErrInvalidRequest, p.ID)
			}
			desc.Interfaces = appendInterfaceUnique(desc.Interfaces, corepackage.Interface{ID: "fes.capture.pc386-native", Major: 1, Minor: 0, Required: false})
		case "de25-native":
			desc.Interfaces = appendInterfaceUnique(desc.Interfaces, corepackage.Interface{ID: "fes.capture.de25-native", Major: 1, Minor: 0, Required: false})
		default:
			return corepackage.Descriptor{}, 0, fmt.Errorf("%w: unsupported PR persona capture value %q", ErrInvalidRequest, p.Capture)
		}
		desc.Interfaces = appendInterfaceUnique(desc.Interfaces, corepackage.Interface{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3, Required: true})
		desc.Interfaces = appendInterfaceUnique(desc.Interfaces, corepackage.Interface{ID: cg.FesComputerInterfaceVideoSessionDisplayID, Major: 1, Minor: 0, Required: true})
	}
	sort.Slice(desc.Interfaces, func(i, j int) bool {
		return desc.Interfaces[i].ID < desc.Interfaces[j].ID
	})
	return desc, caps, nil
}

// DescriptorHasRawCapture reports whether a PR persona descriptor declares a
// supported DE25 CPU-HDMI raw capture interface (v1.0).
func DescriptorHasRawCapture(desc corepackage.Descriptor) bool {
	for _, it := range desc.Interfaces {
		if (it.ID == "fes.capture.de25-native" || it.ID == "fes.capture.pc386-native") &&
			it.Major == 1 && it.Minor == 0 {
			return true
		}
	}
	return false
}

func appendInterfaceUnique(ifaces []corepackage.Interface, next corepackage.Interface) []corepackage.Interface {
	for _, it := range ifaces {
		if it.ID == next.ID {
			return ifaces
		}
	}
	return append(ifaces, next)
}
