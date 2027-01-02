// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestRecoverIdleFromIdleActiveAndFaulted(t *testing.T) {
	ctx := context.Background()
	fpga := newFakeFPGA()
	shell := &fakeShell{}
	eng, err := New(Config{
		FPGA:           fpga,
		SkipBoardCheck: true,
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("dtbo"), nil },
		ReadFile:       func(string) ([]byte, error) { return []byte("rbf-bytes"), nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Recover from idle is a clean no-op.
	resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "recover_idle"})
	if !resp.OK || resp.State != "idle" || resp.Error != nil {
		t.Fatalf("recover from idle = %+v", resp)
	}

	// Recover from active MiSTer shell quiesces, stops disc, removes overlay, releases lease.
	rbf := filepath.Join(t.TempDir(), "core.rbf")
	load := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_development_rbf", ProgrammingProfile: containedDevProfile, RBF: rbf})
	if !load.OK || load.State != "running_development" {
		t.Fatalf("load = %+v", load)
	}
	resp = eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "recover_idle"})
	if !resp.OK || resp.State != "idle" || resp.Error != nil || !shell.quiesced || shell.discStops != 1 || fpga.leased {
		t.Fatalf("recover from active = %+v quiesced=%v discStops=%d leased=%v", resp, shell.quiesced, shell.discStops, fpga.leased)
	}

	// Simulate a failed Stop leaving reboot_required, then verify recover_idle clears it.
	shell2 := &fakeShell{quiesceErr: errors.New("temporary hang")}
	eng.cfg.OpenShell = func(context.Context) (ShellSession, error) { return shell2, nil }
	load2 := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "load_development_rbf", ProgrammingProfile: containedDevProfile, RBF: rbf})
	if !load2.OK {
		t.Fatalf("load2 = %+v", load2)
	}
	stopped := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "stop"})
	if stopped.OK || stopped.State != "reboot_required" {
		t.Fatalf("expected reboot_required on failed stop, got %+v", stopped)
	}
	// If the FPGA lease cannot be acquired, RecoverIdle leaves reboot_required latched without removing overlays.
	fpga.leaseErr = errors.New("lease busy")
	busyRec := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "recover_idle"})
	if busyRec.OK || busyRec.State != "reboot_required" || busyRec.Error == nil || busyRec.Error.Code != "idle_failed" {
		t.Fatalf("recover with busy lease = %+v", busyRec)
	}
	fpga.leaseErr = nil

	// Stop stays latched; RecoverIdle reacquires the lease and clears reboot_required once teardown succeeds.
	stillLatched := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "stop"})
	if stillLatched.OK || stillLatched.State != "reboot_required" {
		t.Fatalf("expected stop to stay latched, got %+v", stillLatched)
	}
	fpga.sawLeaseDeadline = false
	recovered := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "recover_idle"})
	if !recovered.OK || recovered.State != "idle" || recovered.Error != nil || fpga.leased || !fpga.sawLeaseDeadline {
		t.Fatalf("recover from reboot_required = %+v leased=%v sawDeadline=%v", recovered, fpga.leased, fpga.sawLeaseDeadline)
	}
}

func TestClearMediaAndReplaceLiveMedia(t *testing.T) {
	ctx := context.Background()
	fpga := newFakeFPGA()
	shell := &fakeShell{}
	dir := t.TempDir()
	pkgID := "1111111111111111111111111111111111111111111111111111111111111111"
	romPath := filepath.Join(dir, "game.smc")
	romBytes := make([]byte, 1024)
	romBytes[0] = 0xab
	if err := os.WriteFile(romPath, romBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	eng, err := New(Config{
		FPGA:           fpga,
		SkipBoardCheck: true,
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("dtbo"), nil },
		ReadFile:       os.ReadFile,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Idle state rejects clear_media and replace_live_media.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "clear_media", ExpectedPackageID: pkgID, ExpectedGeneration: 1}); resp.OK {
		t.Fatalf("expected clear_media failure while idle, got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "replace_live_media", Path: romPath, ExpectedPackageID: pkgID, ExpectedGeneration: 1}); resp.OK {
		t.Fatalf("expected replace_live_media failure while idle, got %+v", resp)
	}

	// Seed an active MiSTer shell package.
	eng.mu.Lock()
	eng.state = "running_development"
	eng.execution = "development"
	eng.generation = 3
	eng.shell = shell
	coreID := "mister.snes"
	eng.activeCore = &coreID
	eng.activePackage = &ActivePackage{
		PackageID:  pkgID,
		Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: coreID}},
	}
	eng.mu.Unlock()

	// Wrong binding rejected.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "clear_media", ExpectedPackageID: pkgID, ExpectedGeneration: 2}); resp.OK {
		t.Fatalf("expected wrong generation error, got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "replace_live_media", Path: "relative.smc", ExpectedPackageID: pkgID, ExpectedGeneration: 3}); resp.OK {
		t.Fatalf("expected relative path error, got %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "replace_live_media", Path: filepath.Join(dir, "missing.smc"), ExpectedPackageID: pkgID, ExpectedGeneration: 3}); resp.OK {
		t.Fatalf("expected missing file error, got %+v", resp)
	}

	// MiSTer shell cores have no core-side eject command, so clear_media returns unsupported_interface without stopping the disc worker.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "clear_media", ExpectedPackageID: pkgID, ExpectedGeneration: 3}); resp.OK || resp.Error == nil || resp.Error.Code != "unsupported_interface" || shell.discStops != 0 {
		t.Fatalf("clear_media = %+v discStops=%d", resp, shell.discStops)
	}

	// Valid replace_live_media stops disc and loads replacement cartridge with inferred extension.
	if resp := eng.Handle(ctx, Request{Protocol: ProtocolVersion, Operation: "replace_live_media", Path: romPath, ExpectedPackageID: pkgID, ExpectedGeneration: 3}); !resp.OK || shell.discStops != 1 || shell.extension != ".smc" || len(shell.cartridge.Game()) != len(romBytes) {
		t.Fatalf("replace_live_media = %+v discStops=%d ext=%q len=%d", resp, shell.discStops, shell.extension, len(shell.cartridge.Game()))
	}
}
