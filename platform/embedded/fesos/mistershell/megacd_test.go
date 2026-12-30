// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func buildTest32XStream(gameSize int) ([]byte, string) {
	game := make([]byte, gameSize)
	copy(game[0x100:0x108], "SEGA 32X")
	sum := sha256.Sum256(game)

	var buf bytes.Buffer
	buf.WriteString("FESBOOT1")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	sizes := []uint32{2048, 1024, 256}
	for _, sz := range sizes {
		_ = binary.Write(&buf, binary.LittleEndian, uint32(6))
		_ = binary.Write(&buf, binary.LittleEndian, sz)
	}
	for i, sz := range sizes {
		buf.Write(bytes.Repeat([]byte{byte(i + 1)}, int(sz)))
	}
	buf.Write(game)
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func testMegaCdDescriptor(withCart bool) corepackage.Descriptor {
	slots := []corepackage.FirmwareSlotDescriptor{
		{
			ID: "sega32x", Delivery: "mister-ioctl", Required: false,
			WhenExtensions: []string{".cue", ".chd"},
			Files: []corepackage.FirmwareFileDescriptor{
				{Role: "master", TargetIndex: 6, Sizes: []int64{2048}},
				{Role: "slave", TargetIndex: 6, Sizes: []int64{1024}},
			},
		},
	}
	if withCart {
		slots = append(slots, corepackage.FirmwareSlotDescriptor{
			ID: "sega32xcart", Delivery: "mister-ioctl", Required: true,
			WhenExtensions: []string{".32x"},
			Files: []corepackage.FirmwareFileDescriptor{
				{Role: "master", TargetIndex: 6, Sizes: []int64{2048}},
				{Role: "slave", TargetIndex: 6, Sizes: []int64{1024}},
				{Role: "vector", TargetIndex: 6, Sizes: []int64{256}},
			},
		})
	}
	return corepackage.Descriptor{
		Format:   6,
		Core:     corepackage.Core{ID: MegaCdCoreID},
		Target:   corepackage.Target{ProgrammingProfile: "de25-mister-shell-v1"},
		ABI:      corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 6},
		Firmware: &corepackage.FirmwareDeclaration{Slots: slots},
	}
}

func TestMegaCdDescriptorsAndBlankBackup(t *testing.T) {
	if MegaCdBoot(testMegaCdDescriptor(false)) == nil {
		t.Fatal("expected MegaCdBoot for sega32x slot")
	}
	if Is32XCartridgeDescriptor(testMegaCdDescriptor(false)) {
		t.Fatal("expected Is32XCartridgeDescriptor=false without sega32xcart slot")
	}
	if !Is32XCartridgeDescriptor(testMegaCdDescriptor(true)) {
		t.Fatal("expected Is32XCartridgeDescriptor=true with paired slots")
	}
	bram := MegaCdBlankBackup()
	if len(bram) != MegaCdBackupBytes || !bytes.Contains(bram, []byte("SEGA_CD_ROM")) || !bytes.Contains(bram, []byte("RAM_CARTRIDGE___")) {
		t.Fatal("invalid blank Mega-CD BRAM footer")
	}
}

func TestMegaCdDriveStateMachineAndCartridgeValidation(t *testing.T) {
	bios := bytes.Repeat([]byte{0x22}, MegaCdBiosBytes)
	tracks := []CDTrack{{Pregap: 0, Start: 0, Data: true}, {Pregap: 10, Start: 12, Data: false}}
	raw, digest := buildTestRawCD(MegaCdDiscMagic, bios, tracks, 30, nil, nil)
	_, disc, err := OpenRawCD(context.Background(), MegaCdDiscMagic, MegaCdBiosBytes, bytes.NewReader(raw), &nopCloser{}, int64(len(raw)), digest, nil)
	if err != nil {
		t.Fatalf("OpenRawCD: %v", err)
	}
	defer disc.Close()

	drive := newMegaCdDrive(disc, time.Now())
	// Command 2 (TOC), type 4 (track count).
	drive.command([]uint16{0x34, 0, 0x4002, 0, 0})
	if drive.state != mcdTOC || drive.reply[1] != 4 || drive.reply[5] != 2 {
		t.Fatalf("unexpected TOC track count reply: state=%d reply=%v", drive.state, drive.reply)
	}
	// Seek to MSF 00:02:12 (LBA 12, audio track 2) and play.
	// Nibble layout in words[3]: cmd[4]=0, cmd[5]=2, cmd[6]=1, cmd[7]=2 => 0x2120.
	drive.command([]uint16{0x34, 0, 0x0003, 0x2120, 0})
	if drive.state != mcdPlaying || drive.lba != 12 {
		t.Fatalf("unexpected seek state=%d lba=%d", drive.state, drive.lba)
	}
	if !drive.dataMode() {
		// At track 2 Start=12 while playing, it is audio mode.
	} else {
		t.Fatal("expected audio mode at track 2 start")
	}
	// Pause & Stop.
	drive.command([]uint16{0x34, 0, 0x0006, 0, 0})
	if drive.state != mcdPaused {
		t.Fatalf("expected paused state, got %d", drive.state)
	}
	drive.command([]uint16{0x34, 0, 0x00ff, 0, 0})
	if drive.state != mcdStopped || drive.lba != 0 {
		t.Fatalf("expected stopped at lba 0, got state=%d lba=%d", drive.state, drive.lba)
	}

	// Validate 32X cartridge stream.
	stream, gameDigest := buildTest32XStream(4096)
	cart, boot, err := Validate32XCartridge(stream, gameDigest)
	if err != nil {
		t.Fatalf("Validate32XCartridge: %v", err)
	}
	if len(cart.Game()) != 4096 || len(boot) != Sega32XBootBytes {
		t.Fatalf("unexpected 32X lengths: game=%d boot=%d", len(cart.Game()), len(boot))
	}
	if _, _, err := Validate32XCartridge(stream, hex.EncodeToString(make([]byte, 32))); err == nil {
		t.Fatal("expected digest mismatch rejection")
	}
}

func TestLoad32XCartridgeOnMegaCdShell(t *testing.T) {
	clk := newFakeClock()
	f := newFakeShellIO("MegaCD;;F1,MD;", true)
	d, err := Open(context.Background(), f, computer.Limits{Now: clk.Now, Yield: clk.Yield, Timeout: 2 * time.Second}, 6)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	stream, digest := buildTest32XStream(2048)
	if err := d.Load32XCartridge(context.Background(), stream, digest, nil); err != nil {
		t.Fatalf("Load32XCartridge: %v", err)
	}
	f.mu.Lock()
	var sawGame, sawBoot bool
	for _, cmd := range f.fileCmds {
		if len(cmd) == 2 && cmd[0] == 0x55 && cmd[1] == 0x40 {
			sawGame = true
		}
		if len(cmd) == 2 && cmd[0] == 0x55 && cmd[1] == 6 {
			sawBoot = true
		}
	}
	f.mu.Unlock()
	if !sawGame || !sawBoot {
		t.Fatalf("expected slots 0x40 and 6: game=%v boot=%v", sawGame, sawBoot)
	}
	if err := d.Load32XCartridge(context.Background(), stream, digest, nil); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected repeat Load32XCartridge ErrArgument, got %v", err)
	}
	// Repeat Mega-CD load after disc mount must reject without stopping the active worker.
	clk2 := newFakeClock()
	f2 := newFakeShellIO("MegaCD;;F1,MD;", true)
	var bramSector uint16
	var bramReads int
	f2.sdStatus = func() [4]uint16 {
		reads := 0
		for _, cmd := range f2.userCmds {
			if len(cmd) > 0 && cmd[0] == uioSectorRead {
				reads++
			}
		}
		if reads > bramReads {
			bramReads = reads
			bramSector++
		}
		return [4]uint16{0x8001, 0, bramSector, 0}
	}
	d2, err := Open(context.Background(), f2, computer.Limits{Now: clk2.Now, Yield: clk2.Yield, Timeout: 2 * time.Second}, 6)
	if err != nil {
		t.Fatalf("Open d2: %v", err)
	}
	defer d2.StopDisc()
	bios := bytes.Repeat([]byte{0x22}, MegaCdBiosBytes)
	tracks := []CDTrack{{Pregap: 0, Start: 0, Data: true}}
	raw, rawDigest := buildTestRawCD(MegaCdDiscMagic, bios, tracks, 16, nil, nil)
	_, disc, err := OpenRawCD(context.Background(), MegaCdDiscMagic, MegaCdBiosBytes, bytes.NewReader(raw), &nopCloser{}, int64(len(raw)), rawDigest, nil)
	if err != nil {
		t.Fatalf("OpenRawCD: %v", err)
	}
	defer disc.Close()
	if err := d2.LoadMegaCd(context.Background(), bios, disc, MegaCdBlankBackup(), nil); err != nil {
		t.Fatalf("LoadMegaCd: %v", err)
	}
	if err := d2.LoadMegaCd(context.Background(), bios, disc, MegaCdBlankBackup(), nil); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected repeat LoadMegaCd ErrArgument, got %v", err)
	}
	if !d2.HasActiveDisc() {
		t.Fatal("rejected repeat LoadMegaCd stopped active worker")
	}
	if err := d2.Load32XCartridge(context.Background(), stream, digest, nil); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected Load32XCartridge during Mega-CD ErrArgument, got %v", err)
	}
	if !d2.HasActiveDisc() {
		t.Fatal("rejected Load32XCartridge during Mega-CD stopped active worker")
	}
}
