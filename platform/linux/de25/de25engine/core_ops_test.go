// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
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
				ID:          "mister.nes",
				Name:        "NES",
				Description: "Producer-shaped NES MiSTer shell package",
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
			// Matches sources/misteross/boards/de25nano/mister_shell/build.py:port_interfaces().
			Interfaces: []corepackage.Interface{
				{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0, Required: true},
				{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Minor: 0, Required: true},
				{ID: "fes.video.session-display", Major: 1, Minor: 0, Required: true},
				{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0, Required: true},
				{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
				{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3, Required: true},
				{ID: "fes.fabric.de25-hps-window", Major: 1, Minor: 0, Required: true},
				{ID: "fes.memory.hps-ddr", Major: 1, Minor: 0, Required: true},
				{ID: "fes.capture.de25-native", Major: 1, Minor: 0, Required: false},
				{ID: "fes.media.blob", Major: 1, Minor: 0, Required: true},
				{ID: "fes.media.blob-stream", Major: 1, Minor: 0, Required: true},
				{ID: "fes.keyboard.hid", Major: 1, Minor: 0, Required: false},
			},
		},
	}
}

func TestInspectLoadMediaAndCoreOptions(t *testing.T) {
	ctx := context.Background()
	rbf := []byte{0x10, 0x20, 0x30, 0x40}
	media := []byte("FDSDISC")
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
			if path == "/pkgs/nes/core.rbf" {
				return rbf, nil
			}
			if path == "/tmp/game.fds" {
				return media, nil
			}
			return nil, context.DeadlineExceeded
		},
		RuntimeInstanceID: "1234567890abcdef1234567890abcdef",
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// Status omits core_options.
	statusJSON, err := json.Marshal(eng.Status(ctx))
	if err != nil || strings.Contains(string(statusJSON), `"core_options"`) {
		t.Fatalf("status must omit core_options: %s (err=%v)", statusJSON, err)
	}

	// inspect_core accepts full producer-shaped descriptor.
	ir := eng.Handle(ctx, Request{Protocol: 2, Operation: "inspect_core", PackagePath: "/pkgs/nes", PackageID: insp.PackageID})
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
	br := engBad.InspectCore(Request{Protocol: 2, Operation: "inspect_core", PackagePath: "/pkgs/nes", PackageID: insp.PackageID})
	if !br.OK || br.InspectedPackage == nil || br.InspectedPackage.Compatible || br.InspectedPackage.CompatibilityError == nil || br.InspectedPackage.CompatibilityError.Code != "unsupported_target" {
		t.Fatalf("expected unsupported_target compatibility error, got %+v", br)
	}

	// load_core success with full sorted active interfaces.
	lr := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_core", PackagePath: "/pkgs/nes", PackageID: insp.PackageID})
	if !lr.OK || lr.State != "running_development" || lr.ActivePackage == nil || lr.Core == nil || *lr.Core != "mister.nes" || lr.Generation == nil || *lr.Generation != 1 {
		t.Fatalf("unexpected load_core response: %+v", lr)
	}
	if lr.Capabilities.MediaStream == nil || !lr.Capabilities.MediaStream.ValidForProfile(protocol.MisterShellProfile) || len(lr.Capabilities.PadActions) != 1 || lr.Capabilities.PadActions["a"] != "Shoot" {
		t.Fatalf("missing active shell capabilities: %+v", lr.Capabilities)
	}
	if lr.ActivePackage.Observed.ABI != nil || lr.ActivePackage.Observed.BuildID != nil {
		t.Fatalf("de25-mister-shell-v1 must report nil observed identity: %+v", lr.ActivePackage.Observed)
	}
	if len(lr.Capabilities.ActiveInterfaces) != 12 {
		t.Fatalf("expected 12 active interfaces, got %d: %+v", len(lr.Capabilities.ActiveInterfaces), lr.Capabilities.ActiveInterfaces)
	}

	// load_media_stream stale package rejected.
	if r := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media_stream", Path: "/tmp/game.fds", Size: int64(len(media)), ExpectedPackageID: "0000000000000000000000000000000000000000000000000000000000000000", ExpectedGeneration: 1}); r.OK || r.Error == nil || r.Error.Code != "stale_revision" {
		t.Fatalf("expected stale_revision on wrong package_id, got %+v", r)
	}
	// load_media_stream forwards extension="fds" to LoadCartridge.
	mr := eng.Handle(ctx, Request{Protocol: 2, Operation: "load_media_stream", Path: "/tmp/game.fds", Size: int64(len(media)), Extension: "fds", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1})
	if !mr.OK || shell.extension != "fds" {
		t.Fatalf("load_media_stream failed to forward extension: ok=%v ext=%q err=%+v", mr.OK, shell.extension, mr.Error)
	}

	// core_options & set_core_option.
	optsResp := eng.Handle(ctx, Request{Protocol: 2, Operation: "core_options", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1})
	if !optsResp.OK || optsResp.CoreOptions == nil || len(*optsResp.CoreOptions) != 1 || (*optsResp.CoreOptions)[0].Value != 0 {
		t.Fatalf("unexpected core_options: %+v", optsResp)
	}
	setResp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_core_option", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1, ID: 1, Value: 2})
	if !setResp.OK || setResp.CoreOptions == nil || len(*setResp.CoreOptions) != 1 || (*setResp.CoreOptions)[0].Value != 2 {
		t.Fatalf("unexpected set_core_option: %+v", setResp)
	}
	if badSet := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_core_option", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1, ID: 1, Value: 9}); badSet.OK || badSet.Error == nil || badSet.Error.Code != "invalid_request" {
		t.Fatalf("expected invalid_request for out-of-range option value, got %+v", badSet)
	}

	// Empty option list serializes as "core_options":[] instead of being omitted.
	shell.options = nil
	emptyResp := eng.Handle(ctx, Request{Protocol: 2, Operation: "core_options", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1})
	emptyJSON, err := json.Marshal(emptyResp)
	if err != nil || !strings.Contains(string(emptyJSON), `"core_options":[]`) {
		t.Fatalf("expected core_options:[] in empty reply, got %s (err=%v)", emptyJSON, err)
	}

	// Stop clears active package/core/interfaces.
	sr := eng.Stop(ctx)
	if !sr.OK || sr.ActivePackage != nil || sr.Core != nil || len(sr.Capabilities.ActiveInterfaces) != 0 {
		t.Fatalf("Stop did not clear active package state: %+v", sr)
	}
}
