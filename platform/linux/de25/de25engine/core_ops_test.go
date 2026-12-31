// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func testMiSTerInspection(t *testing.T, rbf []byte) corepackage.Inspection {
	t.Helper()
	sum := sha256.Sum256(rbf)
	rbfHash := hex.EncodeToString(sum[:])
	pkgHash := hex.EncodeToString(sha256.New().Sum([]byte("pkg0123456789012345678901234567890123456789012345678901234567890123"))[:32])
	return corepackage.Inspection{
		PackageID: pkgHash,
		Descriptor: corepackage.Descriptor{
			Format: 2,
			Core: corepackage.Core{
				ID:          "mister.snes",
				Name:        "SNES",
				Description: "Test SNES MiSTer shell package",
				Version:     "1.0.0",
			},
			Target: corepackage.Target{
				Platform:           "de25_nano",
				Device:             "A5ED065BB32AE6SR0",
				ProgrammingProfile: "de25-mister-shell-v1",
			},
			Payload: corepackage.Payload{
				File:   "core.rbf",
				Size:   int64(len(rbf)),
				SHA256: rbfHash,
			},
			ABI: corepackage.Contract{
				ID:    "fes.mister-shell",
				Major: 1,
				Minor: 10,
			},
			Interfaces: []corepackage.Interface{
				{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
				{ID: "fes.keyboard.hid", Major: 1, Minor: 0, Required: false},
			},
		},
	}
}

func TestInspectLoadMediaAndCoreOptions(t *testing.T) {
	ctx := context.Background()
	rbf := []byte{0x10, 0x20, 0x30, 0x40}
	media := []byte("FESCART")
	insp := testMiSTerInspection(t, rbf)
	fpga := newFakeFPGA()
	shell := &fakeShell{
		options: []protocol.CoreOption{
			{ID: 1, Page: "General", Label: "Video Mode", Values: []string{"Auto", "NTSC", "PAL"}, Value: 0},
		},
	}

	eng, err := New(Config{
		FPGA:      fpga,
		OpenShell: func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay: func() ([]byte, error) {
			return []byte("DTBO"), nil
		},
		InspectPackage: func(dir string) (corepackage.Inspection, error) {
			return insp, nil
		},
		ReadFile: func(path string) ([]byte, error) {
			if path == "/pkgs/snes/core.rbf" {
				return rbf, nil
			}
			if path == "/tmp/game.sfc" {
				return media, nil
			}
			return nil, context.DeadlineExceeded
		},
		RuntimeInstanceID: "1234567890abcdef1234567890abcdef",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// inspect_core compatible.
	ir := eng.Handle(ctx, Request{Protocol: 2, Operation: "inspect_core", PackagePath: "/pkgs/snes", PackageID: insp.PackageID})
	if !ir.OK || ir.InspectedPackage == nil || !ir.InspectedPackage.Compatible || ir.InspectedPackage.CompatibilityError != nil {
		t.Fatalf("expected compatible inspect_core, got %+v", ir)
	}

	// inspect_core incompatible target.
	badInsp := insp
	badInsp.Descriptor.Target.Platform = "de10_nano"
	engBad, _ := New(Config{
		FPGA:              newFakeFPGA(),
		InspectPackage:    func(string) (corepackage.Inspection, error) { return badInsp, nil },
		RuntimeInstanceID: "1234567890abcdef1234567890abcdee",
	})
	br := engBad.InspectCore(Request{Protocol: 2, Operation: "inspect_core", PackagePath: "/pkgs/snes", PackageID: insp.PackageID})
	if !br.OK || br.InspectedPackage == nil || br.InspectedPackage.Compatible || br.InspectedPackage.CompatibilityError == nil || br.InspectedPackage.CompatibilityError.Code != "unsupported_target" {
		t.Fatalf("expected unsupported_target compatibility error, got %+v", br)
	}

	// load_core success.
	lr := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_core", PackagePath: "/pkgs/snes", PackageID: insp.PackageID})
	if !lr.OK || lr.State != "running_development" || lr.ActivePackage == nil || lr.Core == nil || *lr.Core != "mister.snes" || lr.Generation == nil || *lr.Generation != 1 {
		t.Fatalf("unexpected load_core response: %+v", lr)
	}
	if lr.ActivePackage.Observed.ABI != nil || lr.ActivePackage.Observed.BuildID != nil {
		t.Fatalf("de25-mister-shell-v1 must report nil observed identity: %+v", lr.ActivePackage.Observed)
	}
	if len(lr.Capabilities.ActiveInterfaces) != 2 || lr.Capabilities.ActiveInterfaces[0].ID != "fes.gamepad" || lr.Capabilities.ActiveInterfaces[1].ID != "fes.keyboard.hid" {
		t.Fatalf("unexpected active interfaces: %+v", lr.Capabilities.ActiveInterfaces)
	}

	// load_media_stream stale package rejected.
	if r := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media_stream", Path: "/tmp/game.sfc", Size: int64(len(media)), ExpectedPackageID: "0000000000000000000000000000000000000000000000000000000000000000", ExpectedGeneration: 1}); r.OK || r.Error == nil || r.Error.Code != "stale_revision" {
		t.Fatalf("expected stale_revision on wrong package_id, got %+v", r)
	}
	// load_media_stream valid.
	mr := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media_stream", Path: "/tmp/game.sfc", Size: int64(len(media)), ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1})
	if !mr.OK || !bytes.Equal(shell.media, media) {
		t.Fatalf("load_media_stream failed: ok=%v media=%q", mr.OK, string(shell.media))
	}

	// core_options & set_core_option.
	optsResp := eng.Handle(ctx, Request{Protocol: 2, Operation: "core_options", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1})
	if !optsResp.OK || len(optsResp.CoreOptions) != 1 || optsResp.CoreOptions[0].Value != 0 {
		t.Fatalf("unexpected core_options: %+v", optsResp)
	}
	setResp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_core_option", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1, ID: 1, Value: 2})
	if !setResp.OK || len(setResp.CoreOptions) != 1 || setResp.CoreOptions[0].Value != 2 {
		t.Fatalf("unexpected set_core_option: %+v", setResp)
	}
	if badSet := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_core_option", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1, ID: 1, Value: 9}); badSet.OK || badSet.Error == nil || badSet.Error.Code != "invalid_request" {
		t.Fatalf("expected invalid_request for out-of-range option value, got %+v", badSet)
	}

	// Stop clears active package/core/interfaces.
	sr := eng.Stop(ctx)
	if !sr.OK || sr.ActivePackage != nil || sr.Core != nil || len(sr.Capabilities.ActiveInterfaces) != 0 {
		t.Fatalf("Stop did not clear active package state: %+v", sr)
	}
}
