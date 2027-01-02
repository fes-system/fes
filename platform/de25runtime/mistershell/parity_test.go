// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/sources/software/coreoptions"
)

func buildFESMRA1(names, defaults string, nvram uint32, nvramSize uint32, turn uint32, entries []struct {
	idx  uint32
	data []byte
}) []byte {
	var buf bytes.Buffer
	buf.WriteString(ArcadeMagic)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(entries)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(names)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(defaults)))
	_ = binary.Write(&buf, binary.LittleEndian, nvram)
	_ = binary.Write(&buf, binary.LittleEndian, nvramSize)
	_ = binary.Write(&buf, binary.LittleEndian, turn)
	for _, e := range entries {
		_ = binary.Write(&buf, binary.LittleEndian, e.idx)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(e.data)))
	}
	buf.WriteString(names)
	buf.WriteString(defaults)
	for _, e := range entries {
		buf.Write(e.data)
	}
	return buf.Bytes()
}

func TestArcadePlanLoadAndErrors(t *testing.T) {
	raw := buildFESMRA1("Fire,Jump", "A,B", 2, 128, 2, []struct {
		idx  uint32
		data []byte
	}{
		{0, []byte("PROGRAM")},
		{254, []byte{0x01, 0x02}},
	})
	if !IsArcadeStream(raw) {
		t.Fatal("expected IsArcadeStream=true")
	}
	plan, err := PlanArcadeLoad(raw)
	if err != nil {
		t.Fatalf("PlanArcadeLoad: %v", err)
	}
	if plan.ButtonNames != "Fire,Jump" || plan.ButtonDefaults != "A,B" || plan.Turn != 2 ||
		plan.NVRAMIndex != 2 || plan.NVRAMSize != 128 || len(plan.Downloads) != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if got := raw[plan.Downloads[0].Offset : plan.Downloads[0].Offset+plan.Downloads[0].Size]; string(got) != "PROGRAM" {
		t.Fatalf("download 0 payload=%q", got)
	}
	if plan.Downloads[1].Index != 254 || plan.Downloads[1].Size != 2 {
		t.Fatalf("download 1 unexpected: %+v", plan.Downloads[1])
	}
	if Cps1CoreID == "" || Cps15CoreID == "" || Cps2CoreID == "" || Cps2MaximumBytes != 64<<20 {
		t.Fatal("unexpected CPS constants")
	}

	// Trailing garbage rejected.
	if _, err := PlanArcadeLoad(append(append([]byte(nil), raw...), 0)); !errors.Is(err, ErrInvalidArcadeStream) {
		t.Fatalf("expected ErrInvalidArcadeStream for trailing byte, got %v", err)
	}
	// Bad turn rejected.
	badTurn := append([]byte(nil), raw...)
	binary.LittleEndian.PutUint32(badTurn[28:32], 5)
	if _, err := PlanArcadeLoad(badTurn); !errors.Is(err, ErrInvalidArcadeStream) {
		t.Fatalf("expected ErrInvalidArcadeStream for turn=5, got %v", err)
	}
	// Truncated header / non-magic rejected.
	if _, err := PlanArcadeLoad([]byte("NOPE")); !errors.Is(err, ErrInvalidArcadeStream) {
		t.Fatalf("expected ErrInvalidArcadeStream for bad magic, got %v", err)
	}
}

func TestPs2BytesAndKeyboardPacing(t *testing.T) {
	if got := Ps2Bytes(0x04, true); !bytes.Equal(got, []byte{0x1c}) {
		t.Fatalf("A press=%x, want 1c", got)
	}
	if got := Ps2Bytes(0x04, false); !bytes.Equal(got, []byte{0xf0, 0x1c}) {
		t.Fatalf("A release=%x, want f01c", got)
	}
	if got := Ps2Bytes(hidPause, true); len(got) != 8 {
		t.Fatalf("Pause press len=%d, want 8", len(got))
	}
	if got := Ps2Bytes(hidPause, false); len(got) != 0 {
		t.Fatalf("Pause release=%x, want empty", got)
	}
	if got := Ps2Bytes(hidPrintScreen, true); !bytes.Equal(got, []byte{0xe0, 0x12, 0xe0, 0x7c}) {
		t.Fatalf("PrtSc press=%x", got)
	}
	if got := Ps2Bytes(hidPrintScreen, false); !bytes.Equal(got, []byte{0xe0, 0xf0, 0x7c, 0xe0, 0xf0, 0x12}) {
		t.Fatalf("PrtSc release=%x", got)
	}
	if got := Ps2Bytes(hidFirstModifier+1, true); !bytes.Equal(got, []byte{0x12}) {
		t.Fatalf("LShift press=%x, want 12", got)
	}

	// Test FIFO pacing and drain using fakeShellIO.
	clock := newFakeClock()
	io := newFakeShellIO("TEST;", false)
	d, err := Open(context.Background(), io, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatal(err)
	}
	var kb Keyboard
	kb.Reset()
	var rows [9]uint16
	// Press Pause (8 bytes) + PrintScreen (4 bytes) + 10 letters (10 bytes) = 22 bytes,
	// plus 4 more letters -> exceeds 31? Test overflow by pressing 28 keys first.
	rows[0] = (1 << 4) | (1 << 5) | (1 << 6) // A, B, C
	rows[cg.FesComputerKeyboardModifierRow] = 1 << 0
	kb.SetDesired(rows)
	deadline := time.Now().Add(time.Second)
	if err := kb.Service(context.Background(), d, 100, deadline); err != nil {
		t.Fatalf("kb.Service: %v", err)
	}
	if kb.Pending() {
		t.Fatal("expected all keys sent within 31-byte FIFO budget")
	}
	// Verify modifier presses precede ordinary key presses (Shift+A -> 0x14/0x1c order).
	var kbCmds [][]uint16
	for _, cmd := range io.userCmds {
		if len(cmd) > 0 && cmd[0] == uioKeyboard {
			kbCmds = append(kbCmds, cmd)
		}
	}
	if len(kbCmds) != 4 || kbCmds[0][1] != 0x14 || kbCmds[1][1] != 0x1c {
		t.Fatalf("expected modifier (0x14) before key A (0x1c), got %x", kbCmds)
	}
	// Release A and modifier; ordinary release (0xf0,0x1c) must precede modifier release (0xf0,0x14).
	io.userCmds = nil
	kb.SetDesired([9]uint16{})
	if err := kb.Service(context.Background(), d, 110, deadline); err != nil {
		t.Fatalf("kb.Service release: %v", err)
	}
	kbCmds = nil
	for _, cmd := range io.userCmds {
		if len(cmd) > 0 && cmd[0] == uioKeyboard {
			kbCmds = append(kbCmds, cmd)
		}
	}
	if len(kbCmds) != 4 || kbCmds[0][1] != 0xf0 || kbCmds[0][2] != 0x1c || kbCmds[3][1] != 0xf0 || kbCmds[3][2] != 0x14 {
		t.Fatalf("expected ordinary release before modifier release, got %x", kbCmds)
	}

	// Verify release-before-press and FIFO pacing beyond 31 bytes.
	kb.Reset()
	// Fill 31 bytes via 30 regular keys? Easier: verify with Pause (8B) + 25 keys -> 33B.
	var many [9]uint16
	many[4] = (1 << (hidPause - 64)) // 8 bytes
	many[0] = 0xfff0                 // 12 keys (0x04..0x0f) = 12 bytes
	many[1] = 0x3fff                 // 14 keys (0x10..0x1d) = 14 bytes (total 34 bytes > 31)
	kb.SetDesired(many)
	if err := kb.Service(context.Background(), d, 100, deadline); err != nil {
		t.Fatalf("kb.Service overflow: %v", err)
	}
	if !kb.Pending() {
		t.Fatal("expected Pending()=true when key sequence exceeds 31-byte FIFO budget")
	}
	if err := kb.Service(context.Background(), d, 120, deadline); err != nil {
		t.Fatalf("kb.Service after drain: %v", err)
	}
	if kb.Pending() {
		t.Fatal("expected Pending()=false after FIFO drain")
	}
}

func TestSaveImageReadWriteAndBounds(t *testing.T) {
	save := NewSaveImage([]byte{1, 2, 3, 4})
	if save.blockBytes(0, 512) != 512 || save.takesBurst(0) {
		t.Fatal("unexpected backend settings")
	}
	buf := make([]byte, 8)
	if err := save.readSD(0, 0, 8, buf); err != nil {
		t.Fatal(err)
	}
	want := []byte{1, 2, 3, 4, 0xff, 0xff, 0xff, 0xff}
	if !bytes.Equal(buf, want) || save.ReadBytes() != 8 {
		t.Fatalf("readSD=(%x, readBytes=%d), want %x", buf, save.ReadBytes(), want)
	}
	if err := save.writeSD(0, 1, 8, []byte{0xaa, 0xbb}); err != nil {
		t.Fatal(err)
	}
	if save.Writes() != 1 || len(save.Image()) != 10 || save.Image()[4] != 0xff || save.Image()[8] != 0xaa {
		t.Fatalf("unexpected image after write: writes=%d img=%x", save.Writes(), save.Image())
	}
	// Non-zero slot ignored.
	if err := save.writeSD(1, 0, 512, []byte{9}); err != nil || save.Writes() != 1 {
		t.Fatalf("slot 1 write should be ignored")
	}
	// Exceeding SaveMaximumBytes rejected.
	if err := save.writeSD(0, SaveMaximumBytes/512, 512, []byte{1}); err == nil {
		t.Fatal("expected error writing past SaveMaximumBytes")
	}
}

func TestMultiPadAnalogSdramShapeAndOsd(t *testing.T) {
	clock := newFakeClock()
	io := newFakeShellIO("TEST;;J1,A,B;", false)
	io.status |= cg.FesMisterShellStatusSdramTwoChips
	io.aspect = (2 << 29) | (320 << 16) | 240
	d, err := Open(context.Background(), io, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatal(err)
	}

	if err := d.SetButtonsForPort(context.Background(), 1, 0x0010); err != nil {
		t.Fatalf("SetButtonsForPort(1): %v", err)
	}
	if err := d.SetButtonsForPort(context.Background(), 4, 0); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for port 4, got %v", err)
	}
	if err := d.SetAnalog(context.Background(), 1, 10, -20, 30, -40); err != nil {
		t.Fatalf("SetAnalog: %v", err)
	}
	if err := d.SetAnalog(context.Background(), 4, 0, 0, 0, 0); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for analog port 4, got %v", err)
	}

	// Verify exact UIO joystick1, astick, astick2 commands.
	var gotJoy1, gotLeft, gotRight []uint16
	for _, cmd := range io.userCmds {
		if len(cmd) == 0 {
			continue
		}
		switch cmd[0] {
		case 0x03:
			gotJoy1 = cmd
		case 0x1a:
			gotLeft = cmd
		case 0x3d:
			gotRight = cmd
		}
	}
	if len(gotJoy1) != 3 || gotJoy1[0] != 0x03 {
		t.Fatalf("unexpected joystick1 command: %x", gotJoy1)
	}
	wantLeft := uint16(0xec)<<8 | uint16(0x0a)
	wantRight := uint16(0xd8)<<8 | uint16(0x1e)
	if len(gotLeft) != 3 || gotLeft[1] != 1 || gotLeft[2] != wantLeft {
		t.Fatalf("unexpected astick: %x, want [1a 1 %x]", gotLeft, wantLeft)
	}
	if len(gotRight) != 3 || gotRight[1] != 1 || gotRight[2] != wantRight {
		t.Fatalf("unexpected astick2: %x, want [3d 1 %x]", gotRight, wantRight)
	}

	chips, err := d.SdramChips()
	if err != nil || chips != 2 {
		t.Fatalf("SdramChips()=(%d,%v), want 2", chips, err)
	}
	arx, ary, rot, ok, err := d.PictureShape()
	if err != nil || !ok || arx != 320 || ary != 240 || rot != 2 {
		t.Fatalf("PictureShape()=(%d,%d,%d,%v,%v), want (320,240,2,true,nil)", arx, ary, rot, ok, err)
	}
	if got := d.DisplayTurn(); got != 3 {
		t.Fatalf("core counterclockwise default: got turn %d", got)
	}
	d.arcadeTurn = 1
	if got := d.DisplayTurn(); got != 1 {
		t.Fatalf("explicit horizontal override: got turn %d", got)
	}
	d.arcadeTurn = 0
	if err := d.SetOsd(context.Background(), true); err != nil {
		t.Fatalf("SetOsd(true): %v", err)
	}
	if err := d.SetOsd(context.Background(), false); err != nil {
		t.Fatalf("SetOsd(false): %v", err)
	}
	if len(io.osdCmds) != 2 || io.osdCmds[0][0] != 0x41 || io.osdCmds[1][0] != 0x40 {
		t.Fatalf("unexpected osdCmds: %x", io.osdCmds)
	}
}

func TestLoadArcade(t *testing.T) {
	clock := newFakeClock()
	io := newFakeShellIO("PACMAN;;", true)
	d, err := Open(context.Background(), io, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := d.LoadArcade(context.Background(), []byte("not-arcade"), nil); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for malformed stream, got %v", err)
	}
	stream := buildFESMRA1("Fire,-,Start,Coin", "a,start,select", 4, 8, 2, []struct {
		idx  uint32
		data []byte
	}{
		{idx: 0, data: []byte{1, 2, 3}},
		{idx: 254, data: []byte{9}},
	})
	save := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x11, 0x22, 0x33, 0x44}
	if err := d.LoadArcade(context.Background(), stream, save); err != nil {
		t.Fatalf("LoadArcade: %v", err)
	}
	if got := d.ArcadeTurn(); got != 2 {
		t.Fatalf("ArcadeTurn()=%d want 2", got)
	}
	actions := d.PadActions()
	if actions["a"] != "FIRE" || actions["start"] != "START" || actions["select"] != "COIN" {
		t.Fatalf("MRA labels: %v", actions)
	}
	actions["a"] = "edited"
	if d.PadActions()["a"] != "FIRE" {
		t.Fatal("PadActions leaked driver state")
	}
	// Verify MRA button mapping overrides empty CONF_STR ("-" skips bit 5).
	if err := d.SetButtons(context.Background(), PadA|PadStart|PadSelect); err != nil {
		t.Fatalf("SetButtons: %v", err)
	}
	var gotJoy0 uint32
	for _, cmd := range io.userCmds {
		if len(cmd) >= 3 && cmd[0] == 0x02 {
			gotJoy0 = uint32(cmd[1]) | uint32(cmd[2])<<16
		}
	}
	wantJoy0 := uint32((1 << 4) | (1 << 6) | (1 << 7))
	if gotJoy0 != wantJoy0 {
		t.Fatalf("MRA joy0=%#x want %#x", gotJoy0, wantJoy0)
	}
	// Verify reset held before file transfers and released after.
	var statusWords []uint16
	for _, cmd := range io.userCmds {
		if len(cmd) == 9 && cmd[0] == 0x1e {
			statusWords = append(statusWords, cmd[1])
		}
	}
	if len(statusWords) < 2 || statusWords[0]&1 == 0 || statusWords[len(statusWords)-1]&1 != 0 {
		t.Fatalf("expected reset held then released, got status=%#x", statusWords)
	}
	// Verify 3 slot selections (index 0, 254, and NVRAM index 4).
	var slots []uint16
	for _, cmd := range io.fileCmds {
		if len(cmd) == 2 && cmd[0] == 0x55 {
			slots = append(slots, cmd[1])
		}
	}
	if len(slots) != 3 || slots[0] != 0 || slots[1] != 254 || slots[2] != 4 {
		t.Fatalf("slots=%v want [0 254 4]", slots)
	}
}

func TestLoadNeoGeo(t *testing.T) {
	clock := newFakeClock()
	narrowIO := newFakeShellIO("NEOGEO;;", false)
	narrow, err := Open(context.Background(), narrowIO, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open(narrow): %v", err)
	}
	if err := narrow.LoadNeoGeo(context.Background(), []byte("bad")); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for non-WIDE port, got %v", err)
	}

	io := newFakeShellIO("NEOGEO;;", true)
	io.status |= cg.FesMisterShellStatusSdramTwoChips
	d, err := Open(context.Background(), io, computer.Limits{Timeout: 5 * time.Second, MaxPolls: 100000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open(wide): %v", err)
	}
	if err := d.LoadNeoGeo(context.Background(), []byte("bad")); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for bad FESNEO1, got %v", err)
	}

	container := buildTestNeoGeo(NeoGeoMVS, 1<<20, 128<<10, 128<<10, 0, 0, 256<<10, 0x052, "Super Sidekicks")
	if err := d.LoadNeoGeo(context.Background(), container); err != nil {
		t.Fatalf("LoadNeoGeo: %v", err)
	}
	var sawMemSz, sawMVSReset, sawRelease bool
	for _, cmd := range io.userCmds {
		if len(cmd) == 2 && cmd[0] == 0x31 && cmd[1] == 0x8003 {
			sawMemSz = true
		}
		if len(cmd) == 9 && cmd[0] == 0x1e {
			if cmd[1]&0x3 == 0x3 {
				sawMVSReset = true
			}
			if sawMVSReset && cmd[1]&0x1 == 0 {
				sawRelease = true
			}
		}
	}
	if !sawMemSz || !sawMVSReset || !sawRelease {
		t.Fatalf("sawMemSz=%v sawMVSReset=%v sawRelease=%v", sawMemSz, sawMVSReset, sawRelease)
	}
	// First and last slot selections must be config slot 10.
	var slots []uint16
	for _, cmd := range io.fileCmds {
		if len(cmd) == 2 && cmd[0] == 0x55 {
			slots = append(slots, cmd[1])
		}
	}
	if len(slots) < 3 || slots[0] != 10 || slots[len(slots)-1] != 10 {
		t.Fatalf("slots=%v want first and last slot 10", slots)
	}
}

func TestLoadN64(t *testing.T) {
	clock := newFakeClock()
	narrowIO := newFakeShellIO("N64;;F1,Z64N64V64;", false)
	narrow, err := Open(context.Background(), narrowIO, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open(narrow): %v", err)
	}
	rom := make([]byte, n64HeaderBytes)
	rom[0], rom[1], rom[2], rom[3] = 0x80, 0x37, 0x12, 0x40
	rom[0x3e] = 'P' // PAL
	cart, err := ParseCartridge(rom)
	if err != nil {
		t.Fatalf("ParseCartridge: %v", err)
	}
	if _, err := narrow.LoadN64(context.Background(), cart, "z64", nil); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for non-WIDE N64 port, got %v", err)
	}

	io := newFakeShellIO("N64;;F1,Z64N64V64;", true)
	d, err := Open(context.Background(), io, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open(wide): %v", err)
	}
	// Byte-swapped .v64 input must prepare in a copy and leave cart.Game() untouched.
	v64 := make([]byte, n64HeaderBytes)
	v64[0], v64[1], v64[2], v64[3] = 0x37, 0x80, 0x40, 0x12
	v64[0x3f] = 'P' // swapped PAL country byte at 0x3e
	v64Cart, err := ParseCartridge(v64)
	if err != nil {
		t.Fatalf("ParseCartridge(v64): %v", err)
	}
	game, err := d.LoadN64(context.Background(), v64Cart, "v64", nil)
	if err != nil {
		t.Fatalf("LoadN64: %v", err)
	}
	if !game.PAL {
		t.Fatal("expected PAL=true from .v64 header")
	}
	if v64Cart.Game()[0] != 0x37 {
		t.Fatalf("LoadN64 mutated caller cartridge bytes: got %#x want 0x37", v64Cart.Game()[0])
	}
	var sawStatus, sawFile bool
	for _, cmd := range io.userCmds {
		if len(cmd) == 9 && cmd[0] == 0x1e {
			// PAL bit lives at status bit 79 (word 4 bit 15).
			if (cmd[5]>>15)&1 == 1 {
				sawStatus = true
			}
		}
	}
	for _, cmd := range io.fileCmds {
		if len(cmd) == 2 && cmd[0] == 0x55 {
			sawFile = true
		}
	}
	if !sawStatus || !sawFile {
		t.Fatalf("sawStatus=%v sawFile=%v", sawStatus, sawFile)
	}
	// Applying empty user option overrides must preserve N64-derived status bits (e.g. PAL).
	if err := d.ConfigureOptions(context.Background(), func(coreoptions.Schema) map[string]uint16 {
		return nil
	}); err != nil {
		t.Fatalf("ConfigureOptions: %v", err)
	}
	if (d.statusWords[4]>>15)&1 != 1 {
		t.Fatalf("ConfigureOptions cleared N64 PAL bit: statusWords[4]=%#x", d.statusWords[4])
	}
}

func TestLoadPceDisc(t *testing.T) {
	clock := newFakeClock()
	narrowIO := newFakeShellIO("PCE;;F0,PCE;S0,ISO;", false)
	narrow, err := Open(context.Background(), narrowIO, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open(narrow): %v", err)
	}
	media := make([]byte, PceCdDiscOffset+PceCdSectorBytes*2)
	copy(media[:len(PceCdHeader)], PceCdHeader)
	disc, err := NewPceCd(media)
	if err != nil {
		t.Fatalf("NewPceCd: %v", err)
	}
	if err := narrow.LoadPceDisc(context.Background(), media[:PceCdDiscOffset], disc); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for non-WIDE PCE port, got %v", err)
	}

	wrongIO := newFakeShellIO("NES;;F0,NES;", true)
	wrong, err := Open(context.Background(), wrongIO, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open(wrong): %v", err)
	}
	if err := wrong.LoadPceDisc(context.Background(), media[:PceCdDiscOffset], disc); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for non-PCE core, got %v", err)
	}

	io := newFakeShellIO("PCE;;F0,PCE;S0,ISO;", true)
	d, err := Open(context.Background(), io, computer.Limits{Timeout: time.Second, MaxPolls: 1000, Now: clock.Now, Yield: clock.Yield}, uint16(cg.FesMisterShellVersion&0xffff))
	if err != nil {
		t.Fatalf("Open(wide): %v", err)
	}
	if err := d.LoadPceDisc(context.Background(), []byte("short"), disc); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected ErrArgument for short BIOS, got %v", err)
	}
	if err := d.LoadPceDisc(context.Background(), media[:PceCdDiscOffset], disc); err != nil {
		t.Fatalf("LoadPceDisc: %v", err)
	}
	if !d.HasActiveDisc() {
		t.Fatal("expected HasActiveDisc() == true after LoadPceDisc")
	}
	d.StopDisc()
	if d.HasActiveDisc() {
		t.Fatal("expected HasActiveDisc() == false after StopDisc")
	}
	// Verify System Card sent to slot 0 and SD slot 0 mounted read-only.
	var sawSlot0, sawMount bool
	for _, cmd := range io.fileCmds {
		if len(cmd) == 2 && cmd[0] == 0x55 && cmd[1] == 0 {
			sawSlot0 = true
		}
	}
	for _, cmd := range io.userCmds {
		if len(cmd) >= 2 && cmd[0]&0xff == 0x1c {
			sawMount = true
		}
	}
	if !sawSlot0 || !sawMount {
		t.Fatalf("sawSlot0=%v sawMount=%v", sawSlot0, sawMount)
	}
}
