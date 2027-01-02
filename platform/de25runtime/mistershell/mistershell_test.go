// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Yield() {
	c.mu.Lock()
	c.now = c.now.Add(time.Millisecond)
	c.mu.Unlock()
}

type fakeShellIO struct {
	mu sync.Mutex

	id      uint32
	version uint32
	control uint32
	gpo     uint32
	gpi     uint32
	status  uint32
	aspect  uint32
	fault   uint32
	uart    []uint32

	wide     bool
	config   string
	mask     uint16
	sdStatus func() [4]uint16
	sdReply  [4]uint16

	userCmds   [][]uint16
	fileCmds   [][]uint16
	osdCmds    [][]uint16
	failChunk  int
	chunkCount int
	joyWord    uint32

	activeTarget string
	curCmd       []uint16
	strobeHigh   bool
	ackPollsLeft int

	reply            uint32
	displayBusyLeft  int
	displayRejectMap map[uint32]uint16
	displayLayout    uint16
	displayEnabled   bool
	displaySuppr     bool
	displayCrop960   bool
	displaySlot      uint16
	displaySeq       uint32

	audioCapMagic    uint32
	audioCapOverflow bool
	audioCapFIFO     []uint32
	audioCapClears   int

	burstBank    []uint16
	burstCommits int
	userBurst    int
}

func newFakeShellIO(config string, wide bool) *fakeShellIO {
	return &fakeShellIO{
		id:               g.FesMisterShellIdentity,
		version:          g.FesMisterShellVersion,
		gpo:              g.FesMisterShellGpCoreIdStrobeMask,
		status:           g.FesMisterShellStatusVideoReady | g.FesMisterShellStatusFileReady,
		wide:             wide,
		config:           config,
		displayRejectMap: map[uint32]uint16{},
	}
}

func (f *fakeShellIO) Read32(offset uint32) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch offset {
	case g.FesMisterShellIdOffset:
		return f.id, nil
	case g.FesMisterShellVersionOffset:
		return f.version, nil
	case g.FesMisterShellControlOffset:
		return f.control, nil
	case g.FesMisterShellGpoOffset:
		return f.gpo, nil
	case g.FesMisterShellGpiOffset:
		if f.gpo&g.FesMisterShellGpCoreIdStrobeMask == 0 {
			return g.FesMisterShellCoreMagic, nil
		}
		if f.activeTarget != "" && f.ackPollsLeft > 0 {
			f.ackPollsLeft--
		}
		return f.gpi, nil
	case g.FesMisterShellStatusOffset:
		return f.status, nil
	case g.FesMisterShellAspectOffset:
		return f.aspect, nil
	case g.FesMisterShellFaultOffset:
		return f.fault, nil
	case g.FesMisterShellReplyOffset:
		if f.displayBusyLeft > 0 {
			f.displayBusyLeft--
			if f.displayBusyLeft == 0 {
				f.reply &^= g.FesMisterShellReplyBusy
				f.reply ^= g.FesMisterShellReplyToggle
			}
		}
		return f.reply, nil
	case g.FesMisterShellUartOffset:
		if len(f.uart) == 0 {
			return 0, nil
		}
		v := f.uart[0]
		f.uart = f.uart[1:]
		return v, nil
	case g.FesMisterShellAudioCapCsrOffset:
		csr := (f.audioCapMagic << 16) | uint32(len(f.audioCapFIFO))&g.FesMisterShellAudioCapLevelMask
		if f.audioCapOverflow {
			csr |= g.FesMisterShellAudioCapOverflow
		}
		return csr, nil
	case g.FesMisterShellAudioCapPopOffset:
		if len(f.audioCapFIFO) == 0 {
			return 0, nil
		}
		v := f.audioCapFIFO[0]
		f.audioCapFIFO = f.audioCapFIFO[1:]
		return v, nil
	default:
		return 0, errors.New("unexpected read offset")
	}
}

func (f *fakeShellIO) Write32(offset, value uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch offset {
	case g.FesMisterShellControlOffset:
		f.control = value & g.FesMisterShellControlRun
		return nil
	case g.FesMisterShellFaultOffset:
		f.fault &^= value
		return nil
	case g.FesMisterShellGpoOffset:
		return f.writeGpoLocked(value)
	case g.FesMisterShellDisplayOffset:
		return f.writeDisplayLocked(value)
	case g.FesMisterShellAudioCapCsrOffset:
		if value&g.FesMisterShellAudioCapClear != 0 {
			f.audioCapClears++
			f.audioCapFIFO = nil
			f.audioCapOverflow = false
		}
		return nil
	case g.FesMisterShellFileDataOffset:
		if f.activeTarget == "file" && f.failChunk > 0 && len(f.curCmd) == 1 && f.curCmd[0] == 0x54 && len(f.burstBank) == 0 {
			f.chunkCount++
			if f.chunkCount == f.failChunk {
				return errors.New("injected file chunk bus error")
			}
		}
		f.burstBank = append(f.burstBank, uint16(value), uint16(value>>16))
		return nil
	case g.FesMisterShellFileCommitOffset:
		n := int(value)
		if n > len(f.burstBank) {
			f.fault |= g.FesMisterShellFaultFile
			f.burstBank = nil
			return nil
		}
		f.curCmd = append(f.curCmd, f.burstBank[:n]...)
		f.burstBank = nil
		f.burstCommits++
		if f.activeTarget == "user" {
			f.userBurst++
		}
		return nil
	default:
		return errors.New("unexpected write offset")
	}
}

func (f *fakeShellIO) writeGpoLocked(value uint32) error {
	f.gpo = value
	if value&g.FesMisterShellGpCoreIdStrobeMask == 0 {
		f.gpi = g.FesMisterShellCoreMagic
		return nil
	}
	baseGpi := (g.FesMisterShellGpVersion << g.FesMisterShellGpVersionShift)
	if f.wide {
		baseGpi |= g.FesMisterShellGpWideMask
	}
	var target string
	if value&g.FesMisterShellGpUserSelectMask != 0 {
		target = "user"
	} else if value&g.FesMisterShellGpFileSelectMask != 0 {
		target = "file"
	} else if value&g.FesMisterShellGpOsdSelectMask != 0 {
		target = "osd"
	}
	if target == "" {
		if f.activeTarget != "" && len(f.curCmd) > 0 {
			if f.activeTarget == "user" {
				cp := append([]uint16(nil), f.curCmd...)
				f.userCmds = append(f.userCmds, cp)
				if cp[0] == 0x02 && len(cp) >= 3 {
					f.joyWord = uint32(cp[1]) | (uint32(cp[2]) << 16)
				}
			} else if f.activeTarget == "osd" {
				cp := append([]uint16(nil), f.curCmd...)
				f.osdCmds = append(f.osdCmds, cp)
			} else {
				cp := append([]uint16(nil), f.curCmd...)
				f.fileCmds = append(f.fileCmds, cp)
			}
			f.curCmd = nil
		}
		f.activeTarget = ""
		f.strobeHigh = false
		f.gpi = baseGpi
		return nil
	}
	f.activeTarget = target
	strobe := value&g.FesMisterShellGpStrobeMask != 0
	if strobe && !f.strobeHigh {
		word := uint16(value & g.FesMisterShellGpDataMask)
		f.curCmd = append(f.curCmd, word)
		resp := word
		if target == "user" {
			if f.curCmd[0] == uioSdStatus && f.sdStatus != nil {
				if len(f.curCmd) == 1 {
					f.sdReply = f.sdStatus()
				}
				if len(f.curCmd) <= len(f.sdReply) {
					resp = f.sdReply[len(f.curCmd)-1]
				}
			} else if len(f.curCmd) >= 2 {
				switch f.curCmd[0] {
				case 0x14:
					idx := len(f.curCmd) - 2
					if idx < len(f.config) {
						resp = uint16(f.config[idx])
					} else {
						resp = 0
					}
				case 0x2e:
					resp = f.mask
				}
			}
		}
		if target == "file" && f.failChunk > 0 && f.curCmd[0] == 0x54 && len(f.curCmd) == 2 {
			f.chunkCount++
			if f.chunkCount == f.failChunk {
				return errors.New("injected file chunk bus error")
			}
		}
		f.strobeHigh = true
		f.gpi = baseGpi | g.FesMisterShellGpAckMask | uint32(resp)
	} else if !strobe && f.strobeHigh {
		f.strobeHigh = false
		f.gpi = baseGpi
	}
	return nil
}

func (f *fakeShellIO) writeDisplayLocked(value uint32) error {
	op := uint8(value >> 24)
	idx := uint8(value >> 16)
	arg := uint16(value)
	prevToggle := f.reply & g.FesMisterShellReplyToggle
	nextToggle := prevToggle ^ g.FesMisterShellReplyToggle

	if code, reject := f.displayRejectMap[value]; reject {
		f.reply = nextToggle | g.FesMisterShellReplyError | uint32(code)
		return nil
	}
	var out uint16
	switch uint32(op) {
	case g.FesComputerOpcodeMenuInfo:
		switch idx {
		case 0:
			out = 1280
		case 1:
			out = 720
		case 2:
			out = 5120
		case 3:
			out = uint16((1280 * 720 * 4) & 0xffff)
		case 4:
			out = uint16((1280 * 720 * 4) >> 16)
		case 5:
			out = 0
		case 6:
			out = uint16((4 << 20) >> 16)
		case 7:
			out = pixelFormatPremultRGBA
		case 8:
			out = 2
		case 9:
			var st uint16 = stateQuiesced
			if f.displayLayout != 0 {
				st |= stateConfigured
			}
			if f.displayEnabled {
				st |= stateEnabled
				st &^= stateQuiesced
			}
			out = st
		case 10:
			out = uint16(f.displaySeq)
		case 11:
			out = uint16(f.displaySeq >> 16)
		case 14:
			out = 80
		case 15:
			out = 0
		case 16:
			out = 960
		case 17:
			out = 720
		}
	case g.FesComputerOpcodeMenuConfigure:
		f.displayLayout = arg
	case g.FesComputerOpcodeMenuControl:
		switch idx {
		case 0:
			f.displayEnabled = arg != 0
		case 1:
			f.displaySuppr = arg != 0
			f.displayCrop960 = arg == 7
		}
	case g.FesComputerOpcodeMenuSubmit:
		switch idx {
		case 0:
			f.displaySeq = (f.displaySeq &^ 0xffff) | uint32(arg)
		case 1:
			f.displaySeq = (f.displaySeq & 0xffff) | (uint32(arg) << 16)
		case 2:
			f.displaySlot = arg
		}
	}
	f.reply = nextToggle | uint32(out)
	return nil
}

func TestConfigAndJoystickParsing(t *testing.T) {
	cfg := "NES;coreopts;F,NESFDSNSF,Load *.NES;H0F1,BIN;h1F2,FDS;jn,A,B,Select,Start;"
	if got := CoreName(cfg); got != "NES" {
		t.Fatalf("CoreName=%q want NES", got)
	}
	e, ok := FirstFileEntry(cfg, 0)
	if !ok || e.Slot != 1 || e.Extension != "NES" {
		t.Fatalf("FirstFileEntry(mask=0)=%+v ok=%v", e, ok)
	}
	cfgAfterOpt := "NES;coreopts;O12,Palette,A,B;F,NES,Load *.NES;"
	e, ok = FirstFileEntry(cfgAfterOpt, 0)
	if !ok || e.Slot != 2 || e.Extension != "NES" {
		t.Fatalf("FirstFileEntry(after opt)=%+v ok=%v", e, ok)
	}
	cfgHidden := "TEST;;H0F,OLD;h0F,FDS;"
	e, ok = FirstFileEntry(cfgHidden, 1)
	if !ok || e.Slot != 1 || e.Extension != "FDS" {
		t.Fatalf("FirstFileEntry(mask=1)=%+v ok=%v", e, ok)
	}
	jmap := JoystickMap("NES;;J1,B,A,Select,Start;jn,A|Fire,B,,Start;")
	want := map[uint32]uint32{
		uint32(PadRight): 1 << 0,
		uint32(PadLeft):  1 << 1,
		uint32(PadDown):  1 << 2,
		uint32(PadUp):    1 << 3,
		uint32(PadA):     1 << 4,
		uint32(PadB):     1 << 5,
		uint32(PadStart): 1 << 7,
	}
	if len(jmap) != len(want) {
		t.Fatalf("JoystickMap=%+v want len %d", jmap, len(want))
	}
	for _, entry := range jmap {
		if want[entry.PadBit] != entry.CoreBit {
			t.Fatalf("bit %#x -> %#x want %#x", entry.PadBit, entry.CoreBit, want[entry.PadBit])
		}
	}
}

func TestDriverLifecycleMediaButtonsAndUart(t *testing.T) {
	clk := newFakeClock()
	limits := computer.Limits{Timeout: 500 * time.Millisecond, MaxPolls: 64, Now: clk.Now, Yield: clk.Yield}
	cfg := "NES;;F,NES,Load *.NES;jn,A,B,Select,Start;"
	for _, wide := range []bool{false, true} {
		io := newFakeShellIO(cfg, wide)
		io.fault = g.FesMisterShellFaultPartial
		drv, err := Open(context.Background(), io, limits, 3)
		if err != nil {
			t.Fatalf("Open(wide=%v): %v", wide, err)
		}
		if io.fault != 0 || drv.Minor() != g.FesMisterShellABIMinor || drv.Wide() != wide || drv.CoreName() != "NES" {
			t.Fatalf("unexpected open state fault=%#x minor=%d wide=%v core=%q", io.fault, drv.Minor(), drv.Wide(), drv.CoreName())
		}
		if err := drv.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if io.control != g.FesMisterShellControlRun {
			t.Fatalf("control=%#x want RUN", io.control)
		}
		if err := drv.WaitVideoReady(context.Background()); err != nil {
			t.Fatalf("WaitVideoReady: %v", err)
		}
		if err := drv.SetButtons(context.Background(), PadRight|PadA|PadStart); err != nil {
			t.Fatalf("SetButtons: %v", err)
		}
		if io.joyWord != (1<<0)|(1<<4)|(1<<7) {
			t.Fatalf("joyWord=%#x want %#x", io.joyWord, (1<<0)|(1<<4)|(1<<7))
		}
		rom := bytes.Repeat([]byte{0x4e, 0x45, 0x53, 0x1a, 0xab}, 1025) // >4096 bytes and odd length
		if err := drv.LoadMedia(context.Background(), rom); err != nil {
			t.Fatalf("LoadMedia(wide=%v): %v", wide, err)
		}
		// Reassemble FileIO 0x54 chunks and compare byte-for-byte.
		var got []byte
		sawClose := false
		for _, cmd := range io.fileCmds {
			switch cmd[0] {
			case 0x54:
				for _, w := range cmd[1:] {
					got = append(got, byte(w))
					if wide && len(got) < len(rom) {
						got = append(got, byte(w>>8))
					}
				}
			case 0x53:
				if cmd[1] == 0 {
					sawClose = true
				}
			}
		}
		if !sawClose || !bytes.Equal(got, rom) {
			t.Fatalf("media mismatch wide=%v sawClose=%v got=%d want=%d", wide, sawClose, len(got), len(rom))
		}

		// Mid-stream failure still emits FileIO 0x53 [0] end command.
		io.fileCmds = nil
		io.chunkCount = 0
		io.failChunk = 1
		if err := drv.LoadMedia(context.Background(), rom); err == nil {
			t.Fatal("expected injected failure")
		}
		if len(io.fileCmds) == 0 || io.fileCmds[len(io.fileCmds)-1][0] != 0x53 || io.fileCmds[len(io.fileCmds)-1][1] != 0 {
			t.Fatalf("expected cleanup 0x53 [0], got %+v", io.fileCmds)
		}

		// UART drain (1.2+).
		io.uart = []uint32{
			g.FesMisterShellUartValid | 'O',
			g.FesMisterShellUartValid | g.FesMisterShellUartOverflow | 'K',
		}
		uartBytes, ovf, err := drv.ReadUart(16)
		if err != nil || !ovf || string(uartBytes) != "OK" {
			t.Fatalf("ReadUart=%q ovf=%v err=%v", uartBytes, ovf, err)
		}
		if err := drv.Quiesce(context.Background()); err != nil || io.control != 0 {
			t.Fatalf("Quiesce: control=%#x err=%v", io.control, err)
		}
	}
}

func TestDisplayLifecycleCropFallbackAndRecover(t *testing.T) {
	clk := newFakeClock()
	limits := computer.Limits{Timeout: 500 * time.Millisecond, MaxPolls: 64, Now: clk.Now, Yield: clk.Yield}
	io := newFakeShellIO("NES;;F,NES,Load;", true)
	drv, err := Open(context.Background(), io, limits, 3)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	disp := drv.Display()
	if err := disp.ConfigureSessionDisplay(context.Background()); err != nil {
		t.Fatalf("ConfigureSessionDisplay: %v", err)
	}
	if err := disp.EnableSessionDisplay(context.Background()); err != nil {
		t.Fatalf("EnableSessionDisplay: %v", err)
	}
	info, err := disp.ReadSessionDisplayInfo(context.Background())
	if err != nil || info.PictureWidth != 960 || info.PictureHeight != 720 || !info.Enabled {
		t.Fatalf("ReadSessionDisplayInfo=%+v err=%v", info, err)
	}
	if err := disp.SetSessionDisplayPresenterSuppressed(context.Background(), true); err != nil {
		t.Fatalf("SetPresenterSuppressed: %v", err)
	}
	cropCmd := (uint32(g.FesComputerOpcodeMenuControl) << 24) | (1 << 16) | 7
	io.displayRejectMap[cropCmd] = uint16(g.FesComputerErrorInvalidArgument)
	err = disp.SetSessionDisplayScanoutCrop(context.Background(), true)
	if !errors.Is(err, computer.ErrSessionDisplayCropUnsupported) || disp.Poisoned() {
		t.Fatalf("crop unsupported err=%v poisoned=%v", err, disp.Poisoned())
	}
	if _, err := disp.QuiesceSessionDisplay(context.Background()); err != nil {
		t.Fatalf("QuiesceSessionDisplay: %v", err)
	}

	// Pre-write busy returns an error without poisoning the channel.
	io.reply |= g.FesMisterShellReplyBusy
	if err := disp.EnableSessionDisplay(context.Background()); err == nil || disp.Poisoned() {
		t.Fatalf("expected busy rejection error without poison, err=%v poisoned=%v", err, disp.Poisoned())
	}
	io.reply &^= g.FesMisterShellReplyBusy
	io.displayRejectMap = map[uint32]uint16{}
	// Busy after write causes polling timeout and poisons until Recover settles.
	wrapped := &busyDisplayIO{fakeShellIO: io, makeBusyAfterDisplayWrite: true}
	disp2 := &Display{io: wrapped, limits: computer.Limits{Timeout: 5 * time.Millisecond, MaxPolls: 8, Now: clk.Now, Yield: clk.Yield}}
	if err := disp2.EnableSessionDisplay(context.Background()); err == nil || !disp2.Poisoned() {
		t.Fatalf("expected timeout to poison display, err=%v poisoned=%v", err, disp2.Poisoned())
	}
	io.mu.Lock()
	io.reply &^= g.FesMisterShellReplyBusy
	io.mu.Unlock()
	if err := disp2.Recover(context.Background()); err != nil || disp2.Poisoned() {
		t.Fatalf("Recover err=%v poisoned=%v", err, disp2.Poisoned())
	}
}

type busyDisplayIO struct {
	*fakeShellIO
	makeBusyAfterDisplayWrite bool
}

func (b *busyDisplayIO) Write32(offset, value uint32) error {
	if err := b.fakeShellIO.Write32(offset, value); err != nil {
		return err
	}
	if b.makeBusyAfterDisplayWrite && offset == g.FesMisterShellDisplayOffset {
		b.mu.Lock()
		b.reply |= g.FesMisterShellReplyBusy
		b.mu.Unlock()
	}
	return nil
}

type batchedShellIO struct {
	*fakeShellIO
	batchCalls int
}

func (b *batchedShellIO) WithMisterShellBatch(fn func(computer.IO) error) error {
	b.batchCalls++
	return fn(b.fakeShellIO)
}

func TestOpenRejectsBadIdentityOrEmptyConfig(t *testing.T) {
	clk := newFakeClock()
	limits := computer.Limits{Timeout: 50 * time.Millisecond, MaxPolls: 8, Now: clk.Now, Yield: clk.Yield}
	io := newFakeShellIO("", false)
	if _, err := Open(context.Background(), io, limits, 3); err == nil || !strings.Contains(err.Error(), "empty configuration") {
		t.Fatalf("expected empty config error, got %v", err)
	}
	io.version = 0x00010002
	if _, err := Open(context.Background(), io, limits, 3); !errors.Is(err, ErrIdentity) {
		t.Fatalf("expected ErrIdentity, got %v", err)
	}

	batched := &batchedShellIO{fakeShellIO: newFakeShellIO("NES;;F,NES,Load;", true)}
	drv, err := Open(context.Background(), batched, limits, 3)
	if err != nil || batched.batchCalls < 2 {
		t.Fatalf("expected batch calls during Open, calls=%d err=%v", batched.batchCalls, err)
	}
	beforeDisp := batched.batchCalls
	if err := drv.Display().ConfigureSessionDisplay(context.Background()); err != nil || batched.batchCalls != beforeDisp+1 {
		t.Fatalf("expected 1 batch call for ConfigureSessionDisplay, delta=%d err=%v", batched.batchCalls-beforeDisp, err)
	}
}
