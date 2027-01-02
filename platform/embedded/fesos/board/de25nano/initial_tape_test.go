// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/internal/tapetest"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
)

type tapeCPUFixture struct {
	calls, reads, writes int
	invoke               func([7]uint64) ([4]uint64, error)
}

func (c *tapeCPUFixture) ReadPhysical32(a uint64) (uint32, error) { c.reads++; return uint32(a), nil }
func (c *tapeCPUFixture) WritePhysical32(uint64, uint32) error    { c.writes++; return nil }
func (c *tapeCPUFixture) Invoke(r [7]uint64) ([4]uint64, error)   { c.calls++; return c.invoke(r) }

func TestProgramCPUSelectionRequiresCompiledAgreement(t *testing.T) {
	base := &tapeCPUFixture{}
	for _, pair := range [][2]bool{{false, false}, {false, true}, {true, false}, {true, true}} {
		cpu, err := selectProgramCPU(base, func() (*nativefabric.InitialTapeArena, error) { return nil, errors.New("not yet reserved") }, pair[0], pair[1])
		if pair[0] != pair[1] {
			if err == nil || cpu != nil {
				t.Fatal("mismatched selection accepted", pair)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		_, present := cpu.(nativefabric.InitialTapePlatform)
		if present != pair[0] {
			t.Fatal("unexpected supplier advertisement", pair, present)
		}
		if !present && cpu != base {
			t.Fatal("ordinary transport changed")
		}
		if _, err := cpu.ReadPhysical32(0x104); err != nil {
			t.Fatal(err)
		}
		if err := cpu.WritePhysical32(0x104, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := selectProgramCPU(base, nil, true, true); err == nil {
		t.Fatal("missing arena accessor accepted")
	}
	if _, err := selectProgramCPU(nil, nil, false, false); err == nil {
		t.Fatal("missing transport accepted")
	}
}

func TestBoardTapeHookJoinsFixedArenaToActualCService(t *testing.T) {
	binaryPath := filepath.Join(t.TempDir(), "service")
	args := []string{"-std=c11", "-Wall", "-Wextra", "-Werror", "-fsanitize=undefined", "-fno-sanitize-recover=all", "-I../../../firmware", "../../../firmware/nano_tape.c", "../../../firmware/nano_tape_service.c", "../../../firmware/tests/nano_tape_service_test.c", "-o", binaryPath}
	if out, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		t.Fatalf("C service fixture: %v\n%s", err, out)
	}
	for _, tc := range []struct{ size, mode int }{{917, 0}, {16375, 0}, {917, 104}, {917, 108}, {917, 111}, {917, 114}} {
		t.Run(fmt.Sprintf("%d/%d", tc.size, tc.mode), func(t *testing.T) {
			memory := make([]byte, 8<<20)
			barriers := 0
			arena, err := nativefabric.NewRetainedProgramArena(0x94800000, memory, func() error { barriers++; return nil })
			if err != nil {
				t.Fatal(err)
			}
			previous, err := arena.Reserve([]byte{1, 2, 3, 4})
			if err != nil {
				t.Fatal(err)
			}
			// Model a completed program lease; this supplies no firmware authority.
			if err := previous.PublishConfiguration(make([]byte, nativefabric.ProgramHeaderBytes)); err != nil {
				t.Fatal(err)
			}
			if err := previous.Release(); err != nil {
				t.Fatal(err)
			}
			storage := make([]byte, nativefabric.InitialTapeArenaBytes)
			tape, err := nativefabric.NewInitialTapeArena(nativefabric.InitialTapeArenaBase, storage, arena, func() error { barriers++; return nil })
			if err != nil {
				t.Fatal(err)
			}
			protected := bytes.Clone(memory)
			barriers = 0
			image := make([]byte, tc.size)
			for i := range image {
				image[i] = byte(i*37 + 11)
			}
			var build [16]byte
			b, _ := hex.DecodeString("0123456789abcdef1032547698badcfe")
			copy(build[:], b)
			request := computer.InitialTapeRequest{Image: image, GPO: 0x82000000, CRC32: crc32.ChecksumIEEE(image), Identity: computer.Identity{Build: build, Capabilities: cg.FesComputerCapabilityMediaZx81Tape}}
			scope := nativefabric.BridgeSnapshot{Capabilities: nativefabric.BridgeCapabilities{Mask: 15, ControlMask: 2, HardwareDrainMask: 12, FabricHandshake: nativefabric.FabricHandshakeAbsent}, Owner: 17, Generation: 9, ResetMask: 13, MastersContained: true}
			base := &tapeCPUFixture{}
			base.invoke = tapetest.Caller(t, binaryPath, tc.mode, func() ([]byte, []byte) {
				return storage[nativefabric.InitialTapeMetadataOffset:][:128], storage[:tc.size]
			})
			cpu, err := selectProgramCPU(base, func() (*nativefabric.InitialTapeArena, error) { return tape, nil }, true, true)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := cpu.(nativefabric.InitialTapePlatform).LoadInitialTape(context.Background(), scope, request)
			if !bytes.Equal(memory, protected) {
				t.Fatal("board hook overwrote retained configuration")
			}
			if tc.mode == 0 {
				if err != nil || computer.ValidateInitialTapeReceipt(request, receipt) != nil || barriers != 3 {
					t.Fatal(receipt, err, barriers)
				}
			} else {
				if err == nil || receipt != (computer.InitialTapeReceipt{}) {
					t.Fatal("failed C service completed", receipt, err)
				}
				if _, err := arena.Reserve([]byte{42}); err == nil {
					t.Fatal("uncertain lease overwritten")
				}
			}
			beforeCalls := base.calls
			if (tc.mode == 0 && base.calls != (tc.size+511)/512+2) || base.calls < 1 || base.reads != 0 || base.writes != 0 {
				t.Fatal("hook replayed or fell back to per-word CPU I/O", base)
			}
			if _, err := cpu.(nativefabric.InitialTapePlatform).LoadInitialTape(context.Background(), scope, request); err == nil || base.calls != beforeCalls {
				t.Fatal("tape publication replayed")
			}
		})
	}
}

func TestBoardTapeHookRequiresReservedArena(t *testing.T) {
	base := &tapeCPUFixture{invoke: func([7]uint64) ([4]uint64, error) { t.Fatal("unexpected firmware call"); return [4]uint64{}, nil }}
	cpu, err := selectProgramCPU(base, func() (*nativefabric.InitialTapeArena, error) { return nil, errors.New("arena not yet reserved") }, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cpu.(nativefabric.InitialTapePlatform).LoadInitialTape(context.Background(), nativefabric.BridgeSnapshot{}, computer.InitialTapeRequest{}); err == nil || base.calls != 0 {
		t.Fatal("unreserved source accepted")
	}
}

type tapeC64Fixture struct {
	tapeCPUFixture
	calls []string
}

func (*tapeC64Fixture) WithSpectrumROMBatch(uint64, func(computer.IO) error) error { return nil }
func (*tapeC64Fixture) WithHeldMediaBatch(uint64, func(computer.IO) error) error   { return nil }
func (*tapeC64Fixture) WithInputBatch(uint64, func(computer.IO) error) error       { return nil }

func (c *tapeC64Fixture) WithLiveMediaBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "media")
	return nil
}

func (c *tapeC64Fixture) WithC64SnapshotBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "snapshot")
	return nil
}

func (c *tapeC64Fixture) WithMediaInfoBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "media_info")
	return nil
}

func (c *tapeC64Fixture) WithCoreV2MediaBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "core_v2_media")
	return nil
}

func (c *tapeC64Fixture) WithC64PickerBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "picker")
	return nil
}

func (c *tapeC64Fixture) WithSessionDisplayBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "session_display")
	return nil
}

func (c *tapeC64Fixture) WithMisterShellBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "mister_shell")
	return nil
}

func (c *tapeC64Fixture) WithDreamcastBatch(uint64, func(computer.IO) error) error {
	c.calls = append(c.calls, "dreamcast")
	return nil
}

func (c *tapeC64Fixture) WithScanoutBatch(uint64, func(scanout.SessionScanoutIO) error) error {
	c.calls = append(c.calls, "scanout")
	return nil
}

func (c *tapeC64Fixture) WithMenuCSRBatch(uint64, func(func(uint32) (uint32, error), func(uint32, uint32) error) error) error {
	c.calls = append(c.calls, "menu")
	return nil
}

type tapeMenuOnlyFixture struct {
	tapeCPUFixture
	calls int
}

func (c *tapeMenuOnlyFixture) WithMenuCSRBatch(uint64, func(func(uint32) (uint32, error), func(uint32, uint32) error) error) error {
	c.calls++
	return nil
}

func TestInitialTapeKeepsBothC64LiveApertures(t *testing.T) {
	base := &tapeC64Fixture{}
	cpu, err := selectProgramCPU(base, func() (*nativefabric.InitialTapeArena, error) { return nil, errors.New("unused") }, true, true)
	if err != nil {
		t.Fatal(err)
	}
	live, ok := cpu.(c64LiveBatcher)
	if !ok {
		t.Fatal("initial tape wrapper hid the C64 live apertures")
	}
	menu, ok := cpu.(menuCSRBatcher)
	if !ok {
		t.Fatal("initial tape wrapper hid menuCSRBatcher")
	}
	if err := live.WithC64PickerBatch(0x20010300, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.WithLiveMediaBatch(0x20010300, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.WithC64SnapshotBatch(0x20010300, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.WithMediaInfoBatch(0x20010300, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.WithCoreV2MediaBatch(0x20010300, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.WithSessionDisplayBatch(0x20010300, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.WithScanoutBatch(0x20000000+uint64(cg.FesDe25ScanoutPeripheralOffset), nil); err != nil {
		t.Fatal(err)
	}
	if err := menu.WithMenuCSRBatch(0x20000000, nil); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(base.calls) != "[picker media snapshot media_info core_v2_media session_display scanout menu]" {
		t.Fatal(base.calls)
	}

	minBase := &tapeMenuOnlyFixture{}
	minCPU, err := selectProgramCPU(minBase, func() (*nativefabric.InitialTapeArena, error) { return nil, errors.New("unused") }, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := minCPU.(nativefabric.InitialTapePlatform); !ok {
		t.Fatal("minimal wrapper hid InitialTapePlatform")
	}
	if minMenu, ok := minCPU.(menuCSRBatcher); !ok {
		t.Fatal("minimal wrapper hid menuCSRBatcher")
	} else if err := minMenu.WithMenuCSRBatch(0x20000000, nil); err != nil || minBase.calls != 1 {
		t.Fatalf("unexpected minimal menu batch result: err=%v calls=%d", err, minBase.calls)
	}
}
