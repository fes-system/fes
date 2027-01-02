// SPDX-License-Identifier: GPL-3.0-or-later

package model3loader

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/model3"
)

const (
	streamChunkBytes = 4096
	watchdogInterval = 64 * 1024
	pollSleep        = time.Millisecond
)

// Persistence captures the 128 KiB Backup RAM and 64x16 93C46 EEPROM state.
type Persistence struct {
	HasBackupRAM bool
	BackupRAM    [cg.FesDe25Model3LoaderBackupRamBytes]byte
	HasEEPROM    bool
	EEPROM       [cg.FesDe25Model3LoaderEepromWords]uint16
}

// IO is the 32-bit MMIO bus interface for the Model 3 loader bridge.
type IO interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

// Loader drives the m3_hps_loader_bridge (M3H1) and m3_de25_loader (M3L1)
// peripheral inside a DE25 Sega Model 3 core.
type Loader struct {
	batch        func(func(IO) error) error
	kickWatchdog func()

	mu                sync.Mutex
	active            bool
	inputMode         uint32
	baseSysP1         uint32
	baseSysB1         uint32
	baseAdcLo         uint32
	baseAdcHi         uint32
	p1Buttons         uint16
	p2Buttons         uint16
	stickX            int8
	stickY            int8
	gear              uint8
	prevShiftButtons  uint16
	lastWritten       InputWords
	inputsInitialized bool
}

// New constructs a Model 3 loader bound to batch (a serialized MMIO aperture).
func New(batch func(func(IO) error) error, kickWatchdog func()) *Loader {
	return &Loader{
		batch:        batch,
		kickWatchdog: kickWatchdog,
		baseSysP1:    0xFFFFFFFF,
		baseSysB1:    0x000000FF,
		baseAdcLo:    0x80808080,
		baseAdcHi:    0x80808080,
		gear:         1,
	}
}

func (l *Loader) kick() {
	if l.kickWatchdog != nil {
		l.kickWatchdog()
	}
}

func regReadLocked(bus IO, regOffset uint32) (uint32, error) {
	if err := bus.Write32(cg.FesDe25Model3LoaderAddrOffset, cg.FesDe25Model3LoaderRegPageBit|regOffset); err != nil {
		return 0, err
	}
	return bus.Read32(cg.FesDe25Model3LoaderDataNoincOffset)
}

func regWriteLocked(bus IO, regOffset, value uint32) error {
	if err := bus.Write32(cg.FesDe25Model3LoaderAddrOffset, cg.FesDe25Model3LoaderRegPageBit|regOffset); err != nil {
		return err
	}
	return bus.Write32(cg.FesDe25Model3LoaderDataNoincOffset, value)
}

func (l *Loader) regRead(regOffset uint32) (uint32, error) {
	var val uint32
	err := l.batch(func(bus IO) error {
		v, err := regReadLocked(bus, regOffset)
		val = v
		return err
	})
	return val, err
}

func (l *Loader) regWrite(regOffset, value uint32) error {
	return l.batch(func(bus IO) error {
		return regWriteLocked(bus, regOffset, value)
	})
}

func (l *Loader) bankRead32(addr uint32) (uint32, error) {
	var val uint32
	err := l.batch(func(bus IO) error {
		if err := bus.Write32(cg.FesDe25Model3LoaderAddrOffset, addr&0x2FFFFFFC); err != nil {
			return err
		}
		v, err := bus.Read32(cg.FesDe25Model3LoaderDataNoincOffset)
		val = v
		return err
	})
	return val, err
}

func (l *Loader) waitBridgeIdle(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var st uint32
		err := l.batch(func(bus IO) error {
			v, e := bus.Read32(cg.FesDe25Model3LoaderBridgeStatusOffset)
			st = v
			return e
		})
		if err != nil {
			return err
		}
		if st&cg.FesDe25Model3LoaderBridgeStatusTimedOut != 0 {
			return errors.New("model3loader: bridge timed out")
		}
		if st&cg.FesDe25Model3LoaderBridgeStatusBusy == 0 {
			return nil
		}
		l.kick()
		time.Sleep(pollSleep)
	}
}

func (l *Loader) zeroSecurityRAM(ctx context.Context) error {
	for off := uint32(0); off < cg.FesDe25Model3LoaderSecurityRamBytes; off += streamChunkBytes {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := l.batch(func(bus IO) error {
			if err := bus.Write32(cg.FesDe25Model3LoaderAddrOffset, cg.FesDe25Model3LoaderSecurityRamOffset+off); err != nil {
				return err
			}
			for i := uint32(0); i < streamChunkBytes; i += 4 {
				if err := bus.Write32(cg.FesDe25Model3LoaderDataOffset, 0); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if off%watchdogInterval == 0 {
			l.kick()
			runtime.Gosched()
		}
	}
	return l.waitBridgeIdle(ctx)
}

func (l *Loader) writeBackupRAM(ctx context.Context, data []byte) error {
	if len(data) != 0 && len(data) != int(cg.FesDe25Model3LoaderBackupRamBytes) {
		return fmt.Errorf("model3loader: invalid Backup RAM length %d", len(data))
	}
	for off := uint32(0); off < cg.FesDe25Model3LoaderBackupRamBytes; off += streamChunkBytes {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := l.batch(func(bus IO) error {
			if err := bus.Write32(cg.FesDe25Model3LoaderAddrOffset, cg.FesDe25Model3LoaderBackupRamOffset+off); err != nil {
				return err
			}
			for i := uint32(0); i < streamChunkBytes; i += 4 {
				var w uint32
				if len(data) != 0 {
					w = binary.LittleEndian.Uint32(data[off+i:])
				}
				if err := bus.Write32(cg.FesDe25Model3LoaderDataOffset, w); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if off%watchdogInterval == 0 {
			l.kick()
			runtime.Gosched()
		}
	}
	return l.waitBridgeIdle(ctx)
}

func (l *Loader) readBackupRAM(ctx context.Context, out []byte) error {
	if len(out) != int(cg.FesDe25Model3LoaderBackupRamBytes) {
		return fmt.Errorf("model3loader: invalid Backup RAM output length %d", len(out))
	}
	for off := uint32(0); off < cg.FesDe25Model3LoaderBackupRamBytes; off += streamChunkBytes {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := l.batch(func(bus IO) error {
			if err := bus.Write32(cg.FesDe25Model3LoaderAddrOffset, cg.FesDe25Model3LoaderBackupRamOffset+off); err != nil {
				return err
			}
			for i := uint32(0); i < streamChunkBytes; i += 4 {
				w, err := bus.Read32(cg.FesDe25Model3LoaderDataOffset)
				if err != nil {
					return err
				}
				binary.LittleEndian.PutUint32(out[off+i:], w)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if off%watchdogInterval == 0 {
			l.kick()
			runtime.Gosched()
		}
	}
	return l.waitBridgeIdle(ctx)
}

func (l *Loader) writeSpan(ctx context.Context, dstAddr uint32, img io.ReaderAt, fileOffset int64, byteLen uint32, buf []byte) error {
	if dstAddr&3 != 0 || byteLen&3 != 0 || byteLen == 0 {
		return errors.New("model3loader: unaligned Bank B span")
	}
	var firstWord, lastWord uint32
	for done := uint32(0); done < byteLen; {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := uint32(len(buf))
		if rem := byteLen - done; rem < chunk {
			chunk = rem
		}
		// Read from storage outside the MMIO batch lock.
		if _, err := img.ReadAt(buf[:chunk], fileOffset+int64(done)); err != nil {
			return fmt.Errorf("model3loader: read image offset %#x: %w", fileOffset+int64(done), err)
		}
		if done == 0 {
			firstWord = binary.LittleEndian.Uint32(buf[:4])
		}
		if done+chunk == byteLen {
			lastWord = binary.LittleEndian.Uint32(buf[chunk-4 : chunk])
		}
		at := dstAddr + done
		err := l.batch(func(bus IO) error {
			if err := bus.Write32(cg.FesDe25Model3LoaderAddrOffset, at); err != nil {
				return err
			}
			for off := uint32(0); off < chunk; off += 4 {
				w := binary.LittleEndian.Uint32(buf[off:])
				if err := bus.Write32(cg.FesDe25Model3LoaderDataOffset, w); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		done += chunk
		if done%watchdogInterval == 0 {
			l.kick()
			runtime.Gosched()
		}
	}
	if err := l.waitBridgeIdle(ctx); err != nil {
		return err
	}
	rbFirst, err := l.bankRead32(dstAddr)
	if err != nil {
		return err
	}
	rbLast, err := l.bankRead32(dstAddr + byteLen - 4)
	if err != nil {
		return err
	}
	if rbFirst != firstWord || rbLast != lastWord {
		return fmt.Errorf("model3loader: Bank B readback mismatch at %#x (first %#x!=%#x last %#x!=%#x)",
			dstAddr, rbFirst, firstWord, rbLast, lastWord)
	}
	return nil
}

// ValidateHeader checks that a parsed FESM3R1 stream uses supported steppings
// (Step 1.0–2.1), input modes (0..12), and valid Bank B region bounds on DE25 FesOS.
func ValidateHeader(hdr model3.Header) error {
	switch hdr.Stepping {
	case model3.Stepping10, model3.Stepping15, model3.Stepping20, model3.Stepping21:
	default:
		return fmt.Errorf("model3loader: unsupported Model 3 stepping %d on FesOS", hdr.Stepping)
	}
	if hdr.InputMode > cg.FesDe25Model3LoaderInputModeAnalogJoystick {
		return fmt.Errorf("model3loader: unsupported Model 3 input mode %d on FesOS", hdr.InputMode)
	}
	bankEnd := uint64(cg.FesDe25Model3LoaderBankBBytes)
	vromHiBase := uint64(cg.FesDe25Model3LoaderBankBVromHiOffset)
	vromHiEnd := vromHiBase + uint64(cg.FesDe25Model3LoaderBankBVromHiBytes)
	dsbMpegBase := uint64(cg.FesDe25Model3LoaderBankBDsb2MpegOffset)
	dsbMpegEnd := dsbMpegBase + uint64(cg.FesDe25Model3LoaderBankBDsb2MpegBytes)
	checkSpan := func(base, byteLen uint32) error {
		if base&3 != 0 || byteLen&3 != 0 || byteLen == 0 {
			return errors.New("model3loader: unaligned Bank B span")
		}
		start := uint64(base)
		end := start + uint64(byteLen)
		inBank := end <= bankEnd
		inVromHi := start >= vromHiBase && end <= vromHiEnd
		inDsbMpeg := start >= dsbMpegBase && end <= dsbMpegEnd
		if !inBank && !inVromHi && !inDsbMpeg {
			return fmt.Errorf("model3loader: Bank B span %#x+%#x out of bounds", base, byteLen)
		}
		return nil
	}
	for _, r := range hdr.Regions {
		if err := checkSpan(r.BankBOffset, r.ByteLen); err != nil {
			return err
		}
		if r.MirrorOffset != 0 {
			if err := checkSpan(r.MirrorOffset, r.ByteLen); err != nil {
				return err
			}
		}
	}
	return nil
}

// LoadImage runs while guest_hold == 1: verifies M3H1/M3L1, stops the guest,
// selects stepping, clears RAM, streams every FESM3R1 region (+ mirror),
// verifies readback, initializes Backup RAM, and seeds default inputs.
func (l *Loader) LoadImage(ctx context.Context, hdr model3.Header, img io.ReaderAt, imgSize int64, saved *Persistence) error {
	if l == nil || l.batch == nil || img == nil {
		return errors.New("model3loader: missing loader or image")
	}
	expected := int64(model3.HeaderSize) + hdr.PayloadSize()
	if imgSize != expected {
		return fmt.Errorf("model3loader: image size %d does not match header size %d", imgSize, expected)
	}
	if err := ValidateHeader(hdr); err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.active = false
	l.inputsInitialized = false

	var bridgeID, loaderID uint32
	if err := l.batch(func(bus IO) error {
		var err error
		if bridgeID, err = bus.Read32(cg.FesDe25Model3LoaderBridgeIdOffset); err != nil {
			return err
		}
		if bridgeID != cg.FesDe25Model3LoaderBridgeId {
			return fmt.Errorf("model3loader: bridge ID %#x want %#x", bridgeID, cg.FesDe25Model3LoaderBridgeId)
		}
		loaderID, err = regReadLocked(bus, cg.FesDe25Model3LoaderIdOffset)
		if err != nil {
			return err
		}
		if loaderID != cg.FesDe25Model3LoaderId {
			return fmt.Errorf("model3loader: loader ID %#x want %#x", loaderID, cg.FesDe25Model3LoaderId)
		}
		return nil
	}); err != nil {
		return err
	}

	// Wait for LPDDR4 Bank B memory_ready.
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := l.regRead(cg.FesDe25Model3LoaderStatusOffset)
		if err != nil {
			return err
		}
		if st&cg.FesDe25Model3LoaderStatusAxiFault != 0 {
			return errors.New("model3loader: Bank B AXI fault latched")
		}
		if st&cg.FesDe25Model3LoaderStatusMemoryReady != 0 {
			break
		}
		l.kick()
		time.Sleep(pollSleep)
	}

	// Ensure guest is stopped before clearing and uploading ROMs.
	if err := l.regWrite(cg.FesDe25Model3LoaderCmdOffset, cg.FesDe25Model3LoaderCmdStop); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := l.regRead(cg.FesDe25Model3LoaderStatusOffset)
		if err != nil {
			return err
		}
		if st&cg.FesDe25Model3LoaderStatusRunning == 0 {
			break
		}
		time.Sleep(pollSleep)
	}

	// Configure stepping, 64 MiB VROM, CSkiBoard, and DSB1/DSB2 MPEG audio before clearing RAM.
	var cfg uint32
	switch hdr.Stepping {
	case model3.Stepping15:
		cfg |= cg.FesDe25Model3LoaderCfgStep15
	case model3.Stepping20:
		cfg |= cg.FesDe25Model3LoaderCfgStep20
	case model3.Stepping21:
		cfg |= cg.FesDe25Model3LoaderCfgStep21
	}
	vromHiBase := uint64(cg.FesDe25Model3LoaderBankBVromHiOffset)
	vromHiEnd := vromHiBase + uint64(cg.FesDe25Model3LoaderBankBVromHiBytes)
	dsbMpegBase := uint64(cg.FesDe25Model3LoaderBankBDsb2MpegOffset)
	dsbMpegEnd := dsbMpegBase + uint64(cg.FesDe25Model3LoaderBankBDsb2MpegBytes)
	dsbMpegBank1End := dsbMpegBase + 0x01000000
	inspectSpan := func(base, byteLen uint32) {
		start := uint64(base)
		end := start + uint64(byteLen)
		if start >= vromHiBase && start < vromHiEnd {
			cfg |= cg.FesDe25Model3LoaderCfgVrom64
		}
		if base == cg.FesDe25Model3LoaderBankBDsb2PrgOffset {
			cfg |= cg.FesDe25Model3LoaderCfgDsb2
		}
		if start >= dsbMpegBase && start < dsbMpegEnd {
			cfg |= cg.FesDe25Model3LoaderCfgDsb2
			if end > dsbMpegBank1End {
				cfg |= cg.FesDe25Model3LoaderCfgDsb232m
			}
		}
	}
	for _, r := range hdr.Regions {
		inspectSpan(r.BankBOffset, r.ByteLen)
		if r.MirrorOffset != 0 {
			inspectSpan(r.MirrorOffset, r.ByteLen)
		}
	}
	if hdr.InputMode == cg.FesDe25Model3LoaderInputModeSki {
		cfg |= cg.FesDe25Model3LoaderCfgSki
	}
	if err := l.regWrite(cg.FesDe25Model3LoaderCfgOffset, cfg); err != nil {
		return err
	}
	if cfg != 0 {
		cfgRB, err := l.regRead(cg.FesDe25Model3LoaderCfgOffset)
		if err != nil {
			return err
		}
		if cfgRB&cfg != cfg {
			missing := cfg &^ cfgRB
			msg := "model3loader: loaded Model 3 core does not support Step 1.5"
			switch {
			case missing&cg.FesDe25Model3LoaderCfgDsb232m != 0:
				msg = "model3loader: loaded Model 3 core does not support 32 MiB DSB2 MPEG audio"
			case missing&cg.FesDe25Model3LoaderCfgDsb2 != 0:
				msg = "model3loader: loaded Model 3 core does not support DSB2 MPEG audio"
			case missing&cg.FesDe25Model3LoaderCfgVrom64 != 0:
				msg = "model3loader: loaded Model 3 core does not support 64 MiB VROM"
			case missing&cg.FesDe25Model3LoaderCfgSki != 0:
				msg = "model3loader: loaded Model 3 core does not support Ski Champ drive board"
			case missing&cg.FesDe25Model3LoaderCfgStep21 != 0:
				msg = "model3loader: loaded Model 3 core does not support Step 2.1"
			case missing&cg.FesDe25Model3LoaderCfgStep20 != 0:
				msg = "model3loader: loaded Model 3 core does not support Step 2.0"
			}
			return errors.New(msg)
		}
	}
	if err := l.regWrite(cg.FesDe25Model3LoaderSecKeyOffset, hdr.EncryptionKey); err != nil {
		return err
	}
	if hdr.EncryptionKey != 0 {
		secRB, err := l.regRead(cg.FesDe25Model3LoaderSecKeyOffset)
		if err != nil {
			return err
		}
		if secRB != hdr.EncryptionKey {
			return errors.New("model3loader: loaded Model 3 core does not support 315-5881 security board")
		}
	}

	// Trigger hardware RAM clear and wait for completion.
	if err := l.regWrite(cg.FesDe25Model3LoaderCmdOffset, cg.FesDe25Model3LoaderCmdClr); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		clr, err := l.regRead(cg.FesDe25Model3LoaderClearStatusOffset)
		if err != nil {
			return err
		}
		if clr == cg.FesDe25Model3LoaderClearStatusDone {
			break
		}
		if clr == cg.FesDe25Model3LoaderClearStatusFail {
			return errors.New("model3loader: hardware RAM clear failed")
		}
		l.kick()
		time.Sleep(pollSleep)
	}

	restoreBackup := saved != nil && saved.HasBackupRAM
	if !restoreBackup {
		if err := l.writeBackupRAM(ctx, nil); err != nil {
			return err
		}
	}
	if hdr.EncryptionKey != 0 {
		if err := l.zeroSecurityRAM(ctx); err != nil {
			return err
		}
	}

	buf := make([]byte, streamChunkBytes)
	fileOff := int64(model3.HeaderSize)
	for _, r := range hdr.Regions {
		if err := l.writeSpan(ctx, r.BankBOffset, img, fileOff, r.ByteLen, buf); err != nil {
			return err
		}
		if r.MirrorOffset != 0 {
			if err := l.writeSpan(ctx, r.MirrorOffset, img, fileOff, r.ByteLen, buf); err != nil {
				return err
			}
		}
		fileOff += int64(r.ByteLen)
	}

	if restoreBackup {
		if err := l.writeBackupRAM(ctx, saved.BackupRAM[:]); err != nil {
			return err
		}
	}

	l.inputMode = hdr.InputMode
	l.baseSysP1 = hdr.InitSysP1
	l.baseSysB1 = hdr.InitSysB1
	l.baseAdcLo = hdr.InitAdcLo
	l.baseAdcHi = hdr.InitAdcHi
	l.p1Buttons = 0
	l.p2Buttons = 0
	l.stickX = 0
	l.stickY = 0
	l.gear = 1
	l.prevShiftButtons = 0
	if err := l.batch(func(bus IO) error {
		if err := regWriteLocked(bus, cg.FesDe25Model3LoaderInputSysP1Offset, l.baseSysP1); err != nil {
			return err
		}
		if err := regWriteLocked(bus, cg.FesDe25Model3LoaderInputSysB1Offset, l.baseSysB1); err != nil {
			return err
		}
		if err := regWriteLocked(bus, cg.FesDe25Model3LoaderInputAdcLoOffset, l.baseAdcLo); err != nil {
			return err
		}
		return regWriteLocked(bus, cg.FesDe25Model3LoaderInputAdcHiOffset, l.baseAdcHi)
	}); err != nil {
		return err
	}
	l.lastWritten = InputWords{SysP1: l.baseSysP1, AdcLo: l.baseAdcLo, AdcHi: l.baseAdcHi}
	l.inputsInitialized = true
	return nil
}

// StartGuest waits for ExecHold == 0 after Run releases mailbox_exec_reset,
// issues RUN!, waits for STATUS.running == 1, and loads saved 93C46 EEPROM words.
func (l *Loader) StartGuest(ctx context.Context, saved *Persistence) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var bst uint32
		err := l.batch(func(bus IO) error {
			v, e := bus.Read32(cg.FesDe25Model3LoaderBridgeStatusOffset)
			bst = v
			return e
		})
		if err != nil {
			return err
		}
		if bst&cg.FesDe25Model3LoaderBridgeStatusExecHold == 0 {
			break
		}
		time.Sleep(pollSleep)
	}

	if err := l.regWrite(cg.FesDe25Model3LoaderCmdOffset, cg.FesDe25Model3LoaderCmdRun); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := l.regRead(cg.FesDe25Model3LoaderStatusOffset)
		if err != nil {
			return err
		}
		if st&cg.FesDe25Model3LoaderStatusAxiFault != 0 {
			return errors.New("model3loader: Bank B AXI fault at start")
		}
		if st&cg.FesDe25Model3LoaderStatusRunning != 0 {
			break
		}
		time.Sleep(pollSleep)
	}

	if saved != nil && saved.HasEEPROM {
		if err := l.batch(func(bus IO) error {
			for addr := uint32(0); addr < cg.FesDe25Model3LoaderEepromWords; addr++ {
				if err := regWriteLocked(bus, cg.FesDe25Model3LoaderEepDataOffset, uint32(saved.EEPROM[addr])); err != nil {
					return err
				}
				if err := regWriteLocked(bus, cg.FesDe25Model3LoaderEepCtrlOffset, 0x80000000|addr); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}

	l.active = true
	return nil
}

// ApplyController updates P1 (port 0, buttons + analog stick) or P2 (port 1,
// buttons) and writes only changed M3L1 input registers.
func (l *Loader) ApplyController(port uint8, buttons uint16, stick [2]int8) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.active {
		return nil
	}
	switch port {
	case 0:
		l.p1Buttons = buttons
		l.stickX = stick[0]
		l.stickY = stick[1]
	case 1:
		l.p2Buttons = buttons
	default:
		return fmt.Errorf("model3loader: unsupported controller port %d", port)
	}
	if l.inputMode == cg.FesDe25Model3LoaderInputModeVehicleShift4 {
		const (
			shiftUpMask   = InputR | 0x01
			shiftDownMask = InputL | 0x02
		)
		curShift := l.p1Buttons & (shiftUpMask | shiftDownMask)
		if l.p1Buttons&InputL != 0 && l.p1Buttons&InputR != 0 {
			l.gear = 0 // Neutral chord
		} else {
			upEdge := curShift&shiftUpMask != 0 && l.prevShiftButtons&shiftUpMask == 0
			downEdge := curShift&shiftDownMask != 0 && l.prevShiftButtons&shiftDownMask == 0
			if upEdge && !downEdge && l.gear < 4 {
				l.gear++
			} else if downEdge && !upEdge && l.gear > 1 {
				l.gear--
			}
		}
		l.prevShiftButtons = curShift
	}
	next := EncodeInput(l.inputMode, l.baseSysP1, l.baseAdcLo, l.baseAdcHi, l.p1Buttons, l.p2Buttons, l.stickX, l.stickY, l.gear)
	writeP1 := !l.inputsInitialized || next.SysP1 != l.lastWritten.SysP1
	writeLo := !l.inputsInitialized || next.AdcLo != l.lastWritten.AdcLo
	writeHi := !l.inputsInitialized || next.AdcHi != l.lastWritten.AdcHi
	if !writeP1 && !writeLo && !writeHi {
		return nil
	}
	err := l.batch(func(bus IO) error {
		if writeP1 {
			if err := regWriteLocked(bus, cg.FesDe25Model3LoaderInputSysP1Offset, next.SysP1); err != nil {
				return err
			}
		}
		if writeLo {
			if err := regWriteLocked(bus, cg.FesDe25Model3LoaderInputAdcLoOffset, next.AdcLo); err != nil {
				return err
			}
		}
		if writeHi {
			if err := regWriteLocked(bus, cg.FesDe25Model3LoaderInputAdcHiOffset, next.AdcHi); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	l.lastWritten = next
	l.inputsInitialized = true
	return nil
}

// StopAndSave captures 93C46 EEPROM while running (when capture is true),
// issues STOP, waits for !running, and reads 128 KiB Backup RAM.
func (l *Loader) StopAndSave(ctx context.Context, capture bool) (*Persistence, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.active {
		return nil, nil
	}
	defer func() { l.active = false }()

	var saved *Persistence
	if capture {
		saved = &Persistence{}
	}
	st, err := l.regRead(cg.FesDe25Model3LoaderStatusOffset)
	if err != nil {
		return nil, err
	}
	if saved != nil && st&cg.FesDe25Model3LoaderStatusRunning != 0 {
		if err := l.batch(func(bus IO) error {
			for addr := uint32(0); addr < cg.FesDe25Model3LoaderEepromWords; addr++ {
				if err := regWriteLocked(bus, cg.FesDe25Model3LoaderEepCtrlOffset, addr); err != nil {
					return err
				}
				v, err := regReadLocked(bus, cg.FesDe25Model3LoaderEepDataOffset)
				if err != nil {
					return err
				}
				saved.EEPROM[addr] = uint16(v & 0xFFFF)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		saved.HasEEPROM = true
	}

	if err := l.regWrite(cg.FesDe25Model3LoaderCmdOffset, cg.FesDe25Model3LoaderCmdStop); err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st, err = l.regRead(cg.FesDe25Model3LoaderStatusOffset)
		if err != nil {
			return nil, err
		}
		if st&cg.FesDe25Model3LoaderStatusRunning == 0 {
			break
		}
		time.Sleep(pollSleep)
	}
	if saved != nil {
		if err := l.readBackupRAM(ctx, saved.BackupRAM[:]); err != nil {
			return nil, err
		}
		saved.HasBackupRAM = true
	}
	return saved, nil
}
