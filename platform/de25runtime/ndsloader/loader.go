// SPDX-License-Identifier: GPL-3.0-or-later

package ndsloader

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

const (
	cardBlockBytes        = 64 << 10
	statusReady           = cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusDrained
	sessionIdle           = cg.FesDe25NdsLoaderSessionDrained | cg.FesDe25NdsLoaderSessionWindowIdle
	statusStaging         = statusReady | cg.FesDe25NdsLoaderStatusStaging
	statusStaged          = statusStaging | cg.FesDe25NdsLoaderStatusLoaded
	controllerButtonsMask = 0x0FFF
	stopPollInterval      = time.Millisecond
)

// IO is the minimal 32-bit MMIO contract used by the NDS loader.
type IO interface {
	Read32(offset uint32) (uint32, error)
	Write32(offset, value uint32) error
}

type phase uint8

const (
	phaseIdle phase = iota
	phaseStaged
	phaseRunning
	phaseStopping
	phaseDraining
)

// Loader drives the DE25 NDS1 peripheral over a caller-supplied MMIO batch function.
type Loader struct {
	mu    sync.Mutex
	batch func(func(IO) error) error
	kick  func()
	now   func() time.Time

	phase       phase
	cardSize    uint32
	media       uint32
	controlKeys uint32
	padKeys     [2]uint16
	adcX        [Width]uint16
	adcY        [Height]uint16
	original    []byte
	saveBytes   uint32
}

// New constructs a Loader. kick and now may be nil.
func New(batch func(func(IO) error) error, kick func(), now func() time.Time) *Loader {
	return &Loader{batch: batch, kick: kick, now: now}
}

func (l *Loader) Active() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.phase != phaseIdle
}

func (l *Loader) maybeKick() {
	if l.kick != nil {
		l.kick()
	}
}

func probe(io IO) error {
	id, err := io.Read32(cg.FesDe25NdsLoaderIdOffset)
	if err != nil {
		return err
	}
	if id != cg.FesDe25NdsLoaderId {
		return fmt.Errorf("ndsloader: wrong DS loader id %#x", id)
	}
	ver, err := io.Read32(cg.FesDe25NdsLoaderVersionOffset)
	if err != nil {
		return err
	}
	if ver != cg.FesDe25NdsLoaderVersion {
		return fmt.Errorf("ndsloader: unsupported DS loader version %#x", ver)
	}
	return nil
}

func waitStopped(ctx context.Context, io IO) error {
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		st, err := io.Read32(cg.FesDe25NdsLoaderStatusOffset)
		if err != nil {
			return err
		}
		sess, err := io.Read32(cg.FesDe25NdsLoaderSessionStatusOffset)
		if err != nil {
			return err
		}
		if st&cg.FesDe25NdsLoaderStatusMemoryFault != 0 || sess&cg.FesDe25NdsLoaderSessionMemoryFault != 0 {
			return errors.New("ndsloader: DS memory fault")
		}
		if st&cg.FesDe25NdsLoaderStatusRunning != 0 || sess&cg.FesDe25NdsLoaderSessionRunning != 0 {
			return errors.New("ndsloader: DS guest still running")
		}
		if st&statusReady == statusReady && sess&sessionIdle == sessionIdle {
			return nil
		}
		time.Sleep(stopPollInterval)
	}
}

func seedRTC(io IO, now func() time.Time) error {
	var t time.Time
	if now != nil {
		t = now()
	}
	if t.IsZero() || t.Year() < 2000 || t.Year() > 2099 {
		t = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	bcd := func(v int) uint32 {
		return uint32((v/10)*16 + (v % 10))
	}
	sec := t.Second()
	if sec > 59 {
		sec = 59
	}
	low := (bcd(int(t.Weekday())) << 24) | (bcd(t.Hour()) << 16) | (bcd(t.Minute()) << 8) | bcd(sec)
	high := (bcd(t.Year()-2000) << 16) | (bcd(int(t.Month())) << 8) | bcd(t.Day())
	if err := io.Write32(cg.FesDe25NdsLoaderRtcLowOffset, low); err != nil {
		return err
	}
	return io.Write32(cg.FesDe25NdsLoaderRtcHighOffset, high)
}

func transferRegion(ctx context.Context, io IO, start uint32, data []byte, verify bool) error {
	if len(data) == 0 {
		return nil
	}
	if err := io.Write32(cg.FesDe25NdsLoaderCursorOffset, start); err != nil {
		return err
	}
	for i := 0; i < len(data); i += 4 {
		if ctx != nil && i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		want := binary.LittleEndian.Uint32(data[i : i+4])
		if !verify {
			if err := io.Write32(cg.FesDe25NdsLoaderDataOffset, want); err != nil {
				return err
			}
		} else {
			got, err := io.Read32(cg.FesDe25NdsLoaderDataOffset)
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("ndsloader: readback mismatch at %#x: got %#x want %#x", start+uint32(i), got, want)
			}
		}
	}
	cur, err := io.Read32(cg.FesDe25NdsLoaderCursorOffset)
	if err != nil {
		return err
	}
	if cur != start+uint32(len(data)) {
		return fmt.Errorf("ndsloader: cursor mismatch at %#x: got %#x want %#x", start, cur, start+uint32(len(data)))
	}
	return nil
}

// LoadImage builds the direct-entry boot image, performs 2-pass write+verify staging
// while execution is held, zeros controls, and seeds the BCD RTC.
func (l *Loader) LoadImage(ctx context.Context, card io.ReaderAt, cardSize int64, saveBytes uint32, firmware, bios7, bios9, savedBackup []byte) error {
	if l == nil || l.batch == nil {
		return errors.New("ndsloader: nil loader")
	}
	kind, err := SaveKind(saveBytes)
	if err != nil {
		return err
	}
	if len(savedBackup) > 0 && uint32(len(savedBackup)) != saveBytes {
		return fmt.Errorf("ndsloader: backup size mismatch: got %d want %d", len(savedBackup), saveBytes)
	}
	if (len(bios7) == 0) != (len(bios9) == 0) {
		return errors.New("ndsloader: both ARM7 and ARM9 BIOS images are required when providing BIOS")
	}
	if len(firmware) > 0 && len(firmware) != int(cg.FesDe25NdsLoaderFirmwareBytes) {
		return errors.New("ndsloader: expected 256 KiB DS firmware")
	}
	boot, err := BuildBootImage(card, cardSize, firmware, bios7, bios9)
	if err != nil {
		return err
	}
	if len(boot.InitialPublicSave) > 0 && uint32(len(boot.InitialPublicSave)) != saveBytes {
		return fmt.Errorf("ndsloader: title public save capacity mismatch: got %d want %d", len(boot.InitialPublicSave), saveBytes)
	}
	media := kind
	if len(firmware) > 0 {
		media |= cg.FesDe25NdsLoaderFirmwarePresent
	}
	var saveBuf []byte
	var origCopy []byte
	if len(savedBackup) > 0 {
		saveBuf = bytes.Clone(savedBackup)
		origCopy = bytes.Clone(savedBackup)
	} else if len(boot.InitialPublicSave) > 0 {
		saveBuf = bytes.Clone(boot.InitialPublicSave)
	} else {
		saveBuf = bytes.Repeat([]byte{0xff}, int(saveBytes))
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.phase != phaseIdle {
		return errors.New("ndsloader: previous DS session still owns the loader")
	}

	cardBytes := uint32(cardSize)
	err = l.batch(func(io IO) error {
		if err := probe(io); err != nil {
			return err
		}
		if err := waitStopped(ctx, io); err != nil {
			return err
		}
		st, err := io.Read32(cg.FesDe25NdsLoaderStatusOffset)
		if err != nil {
			return err
		}
		sess, err := io.Read32(cg.FesDe25NdsLoaderSessionStatusOffset)
		if err != nil {
			return err
		}
		if st&(statusReady|cg.FesDe25NdsLoaderStatusRunning|cg.FesDe25NdsLoaderStatusMemoryFault) != statusReady ||
			sess&(sessionIdle|cg.FesDe25NdsLoaderSessionRunning|cg.FesDe25NdsLoaderSessionMemoryFault) != sessionIdle {
			return errors.New("ndsloader: DS is not held and drained")
		}
		if err := io.Write32(cg.FesDe25NdsLoaderCardBytesOffset, cardBytes); err != nil {
			return err
		}
		if err := io.Write32(cg.FesDe25NdsLoaderMediaOffset, media); err != nil {
			return err
		}
		if err := io.Write32(cg.FesDe25NdsLoaderCmdOffset, cg.FesDe25NdsLoaderCmdLoad); err != nil {
			return err
		}
		st, err = io.Read32(cg.FesDe25NdsLoaderStatusOffset)
		if err != nil {
			return err
		}
		cb, err := io.Read32(cg.FesDe25NdsLoaderCardBytesOffset)
		if err != nil {
			return err
		}
		md, err := io.Read32(cg.FesDe25NdsLoaderMediaOffset)
		if err != nil {
			return err
		}
		prog, err := io.Read32(cg.FesDe25NdsLoaderProgressOffset)
		if err != nil {
			return err
		}
		if st != statusStaging || cb != cardBytes || md != media || prog != 0 {
			return fmt.Errorf("ndsloader: DS staging rejected (status=%#x card=%d media=%#x progress=%d)", st, cb, md, prog)
		}
		return nil
	})
	if err != nil {
		return err
	}

	chunk := make([]byte, cardBlockBytes)
	for _, verify := range []bool{false, true} {
		err = l.batch(func(io IO) error {
			l.maybeKick()
			if err := transferRegion(ctx, io, cg.FesDe25NdsLoaderRamBase, boot.RAM[:cg.FesDe25NdsLoaderRamBytes], verify); err != nil {
				return err
			}
			l.maybeKick()
			if err := transferRegion(ctx, io, cg.FesDe25NdsLoaderBios7Base, boot.RAM[bios7Offset:bios7Offset+int(cg.FesDe25NdsLoaderBios7Bytes)], verify); err != nil {
				return err
			}
			if err := transferRegion(ctx, io, cg.FesDe25NdsLoaderBios9Base, boot.RAM[bios9Offset:bios9Offset+int(cg.FesDe25NdsLoaderBios9Bytes)], verify); err != nil {
				return err
			}
			l.maybeKick()
			if err := transferRegion(ctx, io, cg.FesDe25NdsLoaderSaveBase, saveBuf, verify); err != nil {
				return err
			}
			if len(firmware) > 0 {
				l.maybeKick()
				if err := transferRegion(ctx, io, cg.FesDe25NdsLoaderFirmwareBase, firmware, verify); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		for off := int64(0); off < cardSize; off += cardBlockBytes {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			n := int(cardSize - off)
			if n > cardBlockBytes {
				n = cardBlockBytes
			}
			if err := readExactAt(card, off, chunk[:n]); err != nil {
				return err
			}
			aligned := (n + 3) &^ 3
			for i := n; i < aligned; i++ {
				chunk[i] = 0xff
			}
			if err := l.batch(func(io IO) error {
				l.maybeKick()
				return transferRegion(ctx, io, cg.FesDe25NdsLoaderCardBase+uint32(off), chunk[:aligned], verify)
			}); err != nil {
				return err
			}
		}
		// Loading the cartridge header clears DSi memory. Stage extended
		// programs and handoff records after that clear drains.
		for _, region := range boot.Extended {
			if err := l.batch(func(io IO) error {
				l.maybeKick()
				return transferRegion(ctx, io, cg.FesDe25NdsLoaderRamBase+region.Offset, region.Bytes, verify)
			}); err != nil {
				return err
			}
		}
		if err := l.batch(func(io IO) error {
			prog, err := io.Read32(cg.FesDe25NdsLoaderProgressOffset)
			if err != nil {
				return err
			}
			st, err := io.Read32(cg.FesDe25NdsLoaderStatusOffset)
			if err != nil {
				return err
			}
			if prog != cardBytes || st != statusStaged {
				return fmt.Errorf("ndsloader: incomplete DS load (progress=%d want=%d status=%#x)", prog, cardBytes, st)
			}
			return nil
		}); err != nil {
			return err
		}
	}

	if err := l.batch(func(io IO) error {
		if err := io.Write32(cg.FesDe25NdsLoaderTouchOffset, 0); err != nil {
			return err
		}
		if err := io.Write32(cg.FesDe25NdsLoaderMicOffset, 0); err != nil {
			return err
		}
		if err := io.Write32(cg.FesDe25NdsLoaderKeysOffset, 0); err != nil {
			return err
		}
		return seedRTC(io, l.now)
	}); err != nil {
		return err
	}

	l.phase = phaseStaged
	l.cardSize = cardBytes
	l.media = media
	l.controlKeys = 0
	l.padKeys = [2]uint16{}
	l.adcX = boot.ADCX
	l.adcY = boot.ADCY
	l.original = origCopy
	l.saveBytes = saveBytes
	return nil
}

// StartGuest confirms staging and the HPS window grant, then issues RUN!.
func (l *Loader) StartGuest(_ context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.phase != phaseStaged {
		return errors.New("ndsloader: DS image is not staged")
	}
	return l.batch(func(io IO) error {
		if err := probe(io); err != nil {
			return err
		}
		st, err := io.Read32(cg.FesDe25NdsLoaderStatusOffset)
		if err != nil {
			return err
		}
		sess, err := io.Read32(cg.FesDe25NdsLoaderSessionStatusOffset)
		if err != nil {
			return err
		}
		if st != statusStaged || sess != (sessionIdle|cg.FesDe25NdsLoaderSessionGrantValid) {
			return fmt.Errorf("ndsloader: DS staging or window grant incomplete (status=%#x session=%#x)", st, sess)
		}
		l.phase = phaseStopping
		if err := io.Write32(cg.FesDe25NdsLoaderCmdOffset, cg.FesDe25NdsLoaderCmdRun); err != nil {
			return err
		}
		st, err = io.Read32(cg.FesDe25NdsLoaderStatusOffset)
		if err != nil {
			return err
		}
		sess, err = io.Read32(cg.FesDe25NdsLoaderSessionStatusOffset)
		if err != nil {
			return err
		}
		wantStatus := uint32(cg.FesDe25NdsLoaderStatusMemoryReady | cg.FesDe25NdsLoaderStatusRunning)
		wantSess := uint32(cg.FesDe25NdsLoaderSessionGrantValid | cg.FesDe25NdsLoaderSessionRunning)
		if st != wantStatus || (sess&^cg.FesDe25NdsLoaderSessionWindowIdle) != wantSess {
			return fmt.Errorf("ndsloader: DS launch not confirmed (status=%#x session=%#x)", st, sess)
		}
		l.phase = phaseRunning
		return nil
	})
}

// controllerKeyBits puts each DS button where a real DS has it. A pad's A, B,
// X and Y are its bottom, right, left and top buttons: the DS's B, A, Y and X.
var controllerKeyBits = [12]uint{6, 7, 5, 4, 1, 0, 2, 3, 11, 10, 9, 8}

// ApplyController remaps a Protocol 2 button mask (Up, Down, Left, Right, A, B,
// Select, Start, X, Y, L, R) into active-high DS KEYINPUT/EXTKEYIN bits.
func (l *Loader) ApplyController(port uint8, buttons uint16) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.phase != phaseRunning {
		return errors.New("ndsloader: DS guest is not running")
	}
	if port >= 2 || buttons > controllerButtonsMask {
		return errors.New("ndsloader: invalid DS controller input")
	}
	var keys uint16
	b := buttons
	for _, bit := range controllerKeyBits {
		keys |= (b & 1) << bit
		b >>= 1
	}
	other := l.padKeys[port^1]
	word := l.controlKeys | uint32(other) | uint32(keys)
	if err := l.batch(func(io IO) error {
		return io.Write32(cg.FesDe25NdsLoaderKeysOffset, word)
	}); err != nil {
		return err
	}
	l.padKeys[port] = keys
	return nil
}

// SetTouch writes calibrated ADC coordinates for native lower LCD pixel (px, py).
func (l *Loader) SetTouch(px, py uint16, down bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.phase != phaseRunning {
		return errors.New("ndsloader: DS guest is not running")
	}
	if px >= Width || py >= Height {
		return errors.New("ndsloader: touch coordinate outside DS LCD")
	}
	var word uint32
	if down {
		word = uint32(l.adcX[px]) | (uint32(l.adcY[py]) << cg.FesDe25NdsLoaderTouchYShift) | cg.FesDe25NdsLoaderPenDown
	}
	return l.batch(func(io IO) error {
		return io.Write32(cg.FesDe25NdsLoaderTouchOffset, word)
	})
}

func isAllFF(data []byte) bool {
	for _, b := range data {
		if b != 0xff {
			return false
		}
	}
	return true
}

// StopAndSave issues STOP, waits until Bank B and the HPS window drain, and
// optionally reads back the backup RAM region. It suppresses writes when a
// first boot left backup memory untouched (all 0xFF) or unchanged vs original.
func (l *Loader) StopAndSave(ctx context.Context, persist bool) ([]byte, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.phase == phaseIdle {
		return nil, false, nil
	}
	var backup []byte
	changed := false
	err := l.batch(func(io IO) error {
		if l.phase < phaseDraining {
			l.phase = phaseStopping
			if err := probe(io); err != nil {
				return err
			}
			if err := io.Write32(cg.FesDe25NdsLoaderCmdOffset, cg.FesDe25NdsLoaderCmdStop); err != nil {
				return err
			}
			l.phase = phaseDraining
		}
		if err := waitStopped(ctx, io); err != nil {
			return err
		}
		if !persist || l.saveBytes == 0 {
			return nil
		}
		verifyReady := func() error {
			if err := probe(io); err != nil {
				return err
			}
			if err := waitStopped(ctx, io); err != nil {
				return err
			}
			st, err := io.Read32(cg.FesDe25NdsLoaderStatusOffset)
			if err != nil {
				return err
			}
			cb, err := io.Read32(cg.FesDe25NdsLoaderCardBytesOffset)
			if err != nil {
				return err
			}
			md, err := io.Read32(cg.FesDe25NdsLoaderMediaOffset)
			if err != nil {
				return err
			}
			if st != statusReady || cb != l.cardSize || md != l.media {
				return fmt.Errorf("ndsloader: DS media changed before backup (status=%#x card=%d media=%#x)", st, cb, md)
			}
			return nil
		}
		if err := verifyReady(); err != nil {
			return err
		}
		backup = make([]byte, l.saveBytes)
		if err := io.Write32(cg.FesDe25NdsLoaderCursorOffset, cg.FesDe25NdsLoaderSaveBase); err != nil {
			return err
		}
		for off := uint32(0); off < l.saveBytes; off += 4 {
			if ctx != nil && off&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			v, err := io.Read32(cg.FesDe25NdsLoaderDataOffset)
			if err != nil {
				return err
			}
			binary.LittleEndian.PutUint32(backup[off:off+4], v)
		}
		cur, err := io.Read32(cg.FesDe25NdsLoaderCursorOffset)
		if err != nil {
			return err
		}
		if cur != cg.FesDe25NdsLoaderSaveBase+l.saveBytes {
			return fmt.Errorf("ndsloader: wrong DS backup cursor %#x want %#x", cur, cg.FesDe25NdsLoaderSaveBase+l.saveBytes)
		}
		if err := verifyReady(); err != nil {
			return err
		}
		if len(l.original) == 0 && isAllFF(backup) {
			return nil
		}
		if len(l.original) > 0 && bytes.Equal(l.original, backup) {
			return nil
		}
		changed = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	l.phase = phaseIdle
	l.original = nil
	if !changed {
		return nil, false, nil
	}
	return backup, true, nil
}
