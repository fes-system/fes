// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package fpgamgr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBuildOverlayProfiles(t *testing.T) {
	cases := []struct {
		profile OverlayProfile
		want    []string
		notWant []string
	}{
		{
			profile: ProfileFirmwareOnly,
			want:    []string{"/fpga-region", DefaultFirmwareName},
			notWant: []string{"fes,de25-linux-dma-scanout", "partial-fpga-config"},
		},
		{
			profile: ProfileAllocatedScanout,
			want:    []string{"/fpga-region", DefaultFirmwareName, "fes,de25-linux-dma-scanout"},
			notWant: []string{"fes,de25-linux-dma-window", "fes-expansion"},
		},
		{
			profile: ProfileAllocatedScanoutWindow,
			want:    []string{"/fpga-region", DefaultFirmwareName, "fes,de25-linux-dma-scanout", "fes,de25-linux-dma-window"},
			notWant: []string{"fes-expansion"},
		},
		{
			profile: ProfileStaticExpansionBase,
			want:    []string{"/fpga-region", DefaultFirmwareName, "fes,de25-linux-static-expansion", "fes-expansion", "fpga-region"},
		},
		{
			profile: ProfileStaticExpansionPersona,
			want:    []string{"/fpga-region/fes-expansion", DefaultPersonaFirmwareName, "partial-fpga-config"},
			notWant: []string{"fes,de25-linux-dma-scanout"},
		},
		{
			profile: ProfilePersistentHDMIPRBase,
			want:    []string{"/fpga-region", DefaultFirmwareName, "fes,de25-linux-hdmi-pr-shell", "fes-expansion", "fpga-region"},
		},
	}

	for _, tc := range cases {
		blob, err := BuildOverlay(tc.profile)
		if err != nil {
			t.Fatalf("profile %d: BuildOverlay: %v", tc.profile, err)
		}
		if len(blob) < 56 {
			t.Fatalf("profile %d: invalid length %d", tc.profile, len(blob))
		}
		magic := binary.BigEndian.Uint32(blob[0:4])
		totalSize := binary.BigEndian.Uint32(blob[4:8])
		offStruct := binary.BigEndian.Uint32(blob[8:12])
		offStrings := binary.BigEndian.Uint32(blob[12:16])
		offRsv := binary.BigEndian.Uint32(blob[16:20])
		ver := binary.BigEndian.Uint32(blob[20:24])
		lastComp := binary.BigEndian.Uint32(blob[24:28])
		sizeStrings := binary.BigEndian.Uint32(blob[32:36])
		sizeStruct := binary.BigEndian.Uint32(blob[36:40])
		if magic != 0xd00dfeed || ver != 17 || lastComp != 16 || offRsv != 40 || offStruct != 56 || sizeStruct%4 != 0 {
			t.Fatalf("profile %d: bad FDT header magic=%#x ver=%d last=%d rsv=%d struct=%d sizeStruct=%d",
				tc.profile, magic, ver, lastComp, offRsv, offStruct, sizeStruct)
		}
		if int(totalSize) != len(blob) || offStrings != offStruct+sizeStruct || offStrings+sizeStrings != totalSize {
			t.Fatalf("profile %d: inconsistent FDT sizes total=%d len=%d", tc.profile, totalSize, len(blob))
		}
		for _, sub := range tc.want {
			if !bytes.Contains(blob, []byte(sub)) {
				t.Errorf("profile %d: missing %q in overlay", tc.profile, sub)
			}
		}
		for _, sub := range tc.notWant {
			if bytes.Contains(blob, []byte(sub)) {
				t.Errorf("profile %d: unexpected %q in overlay", tc.profile, sub)
			}
		}
	}

	if _, err := BuildOverlay(OverlayProfile(99)); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("expected ErrInvalidProfile, got %v", err)
	}
}

func TestManagerStageApplyRemoveAndBoardModel(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "config")
	overlaysDir := filepath.Join(cfg, "device-tree", "overlays")
	fwDir := filepath.Join(root, "run-fw")
	defFWDir := filepath.Join(root, "lib-fw")
	statePath := filepath.Join(root, "state")
	searchPath := filepath.Join(root, "search")
	modelPath := filepath.Join(root, "model")
	leasePath := filepath.Join(root, "computer.lock")

	for _, dir := range []string{overlaysDir, defFWDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(statePath, []byte("operating\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(searchPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPath, []byte(ExpectedBoardModel+"\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

	def := DefaultPaths()
	if def.ConfigFS == "" || def.StatePath == "" {
		t.Fatal("DefaultPaths returned empty fields")
	}

	mgr := New(Paths{
		ConfigFS:           cfg,
		FirmwareDir:        fwDir,
		DefaultFirmwareDir: defFWDir,
		StatePath:          statePath,
		SearchPath:         searchPath,
		LeasePath:          leasePath,
		ModelPath:          modelPath,
	})
	defer func() { _ = mgr.Close() }()

	if err := mgr.VerifyBoardModel(); err != nil {
		t.Fatalf("VerifyBoardModel: %v", err)
	}
	if err := os.WriteFile(modelPath, []byte("Wrong Board\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.VerifyBoardModel(); !errors.Is(err, ErrBoardModel) {
		t.Fatalf("expected ErrBoardModel, got %v", err)
	}

	// Stage rejects bad filename and occupied fallback.
	if err := mgr.StageFirmware("../evil.rbf", []byte{1}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument, got %v", err)
	}
	if err := mgr.StageFirmware(DefaultFirmwareName, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty rbf, got %v", err)
	}
	occupied := filepath.Join(defFWDir, DefaultFirmwareName)
	if err := os.WriteFile(occupied, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.StageFirmware(DefaultFirmwareName, []byte("new")); !errors.Is(err, ErrFallbackOccupied) {
		t.Fatalf("expected ErrFallbackOccupied, got %v", err)
	}
	if err := os.Remove(occupied); err != nil {
		t.Fatal(err)
	}

	if err := mgr.StageFirmware(DefaultFirmwareName, []byte("rbf-bytes")); err != nil {
		t.Fatalf("StageFirmware: %v", err)
	}
	staged, err := os.ReadFile(filepath.Join(fwDir, DefaultFirmwareName))
	if err != nil || string(staged) != "rbf-bytes" {
		t.Fatalf("staged content mismatch: %q, err=%v", staged, err)
	}

	// Model real sysfs firmware_class.path semantics: a one-byte NUL clears
	// the parameter, while a zero-byte write does not.
	var searchWrites [][]byte
	mgr.writeSearch = func(path string, payload []byte) error {
		cp := append([]byte(nil), payload...)
		searchWrites = append(searchWrites, cp)
		if len(payload) == 0 {
			return nil
		}
		if len(payload) == 1 && payload[0] == 0 {
			return os.WriteFile(path, nil, 0o600)
		}
		return os.WriteFile(path, payload, 0o600)
	}

	dtbo, err := BuildOverlay(ProfileAllocatedScanout)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.ApplyOverlay(DefaultOverlayName, dtbo); err == nil {
		t.Fatal("expected error when fake configfs does not populate status")
	}
	if _, err := os.Stat(filepath.Join(fwDir, DefaultFirmwareName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed overlay left staged firmware: %v", err)
	}
	if len(searchWrites) != 2 || string(searchWrites[0]) != fwDir || !bytes.Equal(searchWrites[1], []byte{0}) {
		t.Fatalf("unexpected firmware search writes: %q", searchWrites)
	}
	searchAfter, err := os.ReadFile(searchPath)
	if err != nil || len(searchAfter) != 0 {
		t.Fatalf("search path not cleared on error: %q, err=%v", searchAfter, err)
	}

	// Verify readback mismatch is surfaced as ErrSearchOverride.
	mgr.writeSearch = func(string, []byte) error { return nil }
	if err := os.WriteFile(searchPath, []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.setSearchPath(""); !errors.Is(err, ErrSearchOverride) {
		t.Fatalf("expected ErrSearchOverride on stale readback, got %v", err)
	}
	mgr.writeSearch = nil
	overlayDir := filepath.Join(overlaysDir, DefaultOverlayName)
	if err := os.WriteFile(filepath.Join(overlayDir, "status"), []byte("applied\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(overlayDir, "dtbo")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(overlayDir, "status")); err != nil {
		t.Fatal(err)
	}
	if err := mgr.RemoveOverlay(DefaultOverlayName); err != nil {
		t.Fatalf("RemoveOverlay: %v", err)
	}

	// Test flock mutual exclusion between two managers.
	mgr2 := New(Paths{LeasePath: leasePath})
	ctx1, cancel1 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel1()
	if err := mgr.AcquireLease(ctx1); err != nil {
		t.Fatalf("mgr.AcquireLease: %v", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel2()
	if err := mgr2.AcquireLease(ctx2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded while lease held, got %v", err)
	}
	if err := mgr.ReleaseLease(); err != nil {
		t.Fatalf("mgr.ReleaseLease: %v", err)
	}
	ctx3, cancel3 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel3()
	if err := mgr2.AcquireLease(ctx3); err != nil {
		t.Fatalf("mgr2.AcquireLease after release: %v", err)
	}
	if err := mgr2.Close(); err != nil {
		t.Fatalf("mgr2.Close: %v", err)
	}
}
