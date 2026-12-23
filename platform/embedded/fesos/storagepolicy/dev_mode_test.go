// SPDX-License-Identifier: GPL-3.0-or-later
package storagepolicy

import (
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
)

func TestDevModeParseAndRead(t *testing.T) {
	if got, err := ReadDevMode(fstest.MapFS{}); err != nil || got != (DevModeSettings{}) {
		t.Fatalf("missing file: got=%+v err=%v", got, err)
	}
	got, err := ParseDevMode([]byte(`{"enabled":true,"hold":true}`))
	if err != nil || !got.Enabled || !got.Hold {
		t.Fatalf("enabled+hold: got=%+v err=%v", got, err)
	}
	// ParseDevMode preserves Hold so PUT validation can reject enabled=false, hold=true.
	got, err = ParseDevMode([]byte(`{"enabled":false,"hold":true}`))
	if err != nil || got.Enabled || !got.Hold {
		t.Fatalf("ParseDevMode preserves hold: got=%+v err=%v", got, err)
	}
	// ReadDevMode clears Hold when enabled is false to match kitdev.Store.State().
	readDisabled, err := ReadDevMode(fstest.MapFS{
		DevModePath: &fstest.MapFile{Data: []byte(`{"enabled":false,"hold":true}`)},
	})
	if err != nil || readDisabled.Enabled || readDisabled.Hold {
		t.Fatalf("ReadDevMode disabled clears hold: got=%+v err=%v", readDisabled, err)
	}
	for _, bad := range []string{
		"",
		"null",
		`{"enabled":true,"extra":1}`,
		`{"enabled":true,"enabled":false}`,
		`{"enabled":"yes"}`,
		strings.Repeat(" ", MaxDevModeBytes+1),
	} {
		if _, err := ParseDevMode([]byte(bad)); !errors.Is(err, ErrInvalidDevMode) {
			t.Fatalf("expected ErrInvalidDevMode for %q, got %v", bad, err)
		}
	}
	if _, err := EncodeDevMode(DevModeSettings{Enabled: false, Hold: true}); !errors.Is(err, ErrDevModeOff) {
		t.Fatalf("expected ErrDevModeOff")
	}
}

func TestWriteDevModeAllowsOnlyDevModeUnderDualBootPolicy(t *testing.T) {
	ctx := context.Background()
	const totalSectors = 131072
	const linuxStart = 70000
	const linuxCount = 4096
	card := newSyntheticFATCard(0x78, totalSectors, 2048, 66600, 0x0b, false)
	mbr := card.data[0]
	row2 := mbr[446+16 : 462+16]
	row2[0] = 0x00
	row2[4] = 0x83
	binary.LittleEndian.PutUint32(row2[8:], linuxStart)
	binary.LittleEndian.PutUint32(row2[12:], linuxCount)
	card.data[0] = mbr
	var sentinel [block.SectorSize]byte
	for i := range sentinel {
		sentinel[i] = 0xa5
	}
	for lba := uint64(linuxStart); lba < linuxStart+linuxCount; lba++ {
		card.data[lba] = sentinel
	}
	prep, err := MountAppliance(ctx, card, AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"FES", "fogcast"} {
		if err := prep.MkdirAll(ctx, dir); err != nil {
			t.Fatal(dir, err)
		}
	}
	if err := prep.CreateFile(ctx, "u-boot.itb", []byte("selector-fit-bytes")); err != nil {
		t.Fatal(err)
	}
	if err := prep.CreateFile(ctx, "FES/UPLOAD.BIN", []byte("tamago-fit")); err != nil {
		t.Fatal(err)
	}
	if err := prep.CreateFile(ctx, "fogcast/agent.toml", []byte("token = \"abc\"\n")); err != nil {
		t.Fatal(err)
	}

	vol, err := MountAppliance(ctx, card, DualBootAppliancePolicy())
	if err != nil {
		t.Fatalf("MountAppliance: %v", err)
	}
	if _, err := vol.WriteDevMode(ctx, DevModeSettings{Enabled: false, Hold: true}); !errors.Is(err, ErrDevModeOff) {
		t.Fatalf("expected ErrDevModeOff, got %v", err)
	}
	saved, err := vol.WriteDevMode(ctx, DevModeSettings{Enabled: true, Hold: true})
	if err != nil || !saved.Enabled || !saved.Hold {
		t.Fatalf("WriteDevMode enable+hold: got=%+v err=%v", saved, err)
	}
	readBack, err := ReadDevMode(vol)
	if err != nil || readBack != saved {
		t.Fatalf("ReadDevMode: got=%+v err=%v", readBack, err)
	}
	// Turning developer mode off clears hold.
	saved, err = vol.WriteDevMode(ctx, DevModeSettings{Enabled: false})
	if err != nil || saved.Enabled || saved.Hold {
		t.Fatalf("WriteDevMode disable: got=%+v err=%v", saved, err)
	}
	// Other fogcast/* files stay strictly write-protected.
	if err := vol.ReplaceFile(ctx, "fogcast/agent.toml", []byte("evil")); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("expected ErrWriteProtected on fogcast/agent.toml, got %v", err)
	}
	if err := vol.ReplaceFile(ctx, DevModePath, []byte(`{"enabled":true}`)); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("expected ErrWriteProtected on direct ReplaceFile of dev-mode.json, got %v", err)
	}
}
