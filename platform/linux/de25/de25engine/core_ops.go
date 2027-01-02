// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

const (
	de25PlatformName = "de25_nano"
	misterProfile    = "de25-mister-shell-v1"
	maxMediaBytes    = 64 << 20
	maxPathBytes     = 4095
)

func checkPackageCompatibility(desc corepackage.Descriptor, caps Capabilities) ([]Interface, *ErrorPayload) {
	if desc.Target.Platform != de25PlatformName {
		return nil, &ErrorPayload{
			Code:    "unsupported_target",
			Message: fmt.Sprintf("package targets %q (want %q)", desc.Target.Platform, de25PlatformName),
			Phase:   "compatibility",
		}
	}
	if desc.Target.ProgrammingProfile != misterProfile {
		return nil, &ErrorPayload{
			Code:    "unsupported_programming_profile",
			Message: fmt.Sprintf("programming profile %q unsupported by de25engine", desc.Target.ProgrammingProfile),
			Phase:   "compatibility",
		}
	}
	var matched *ABI
	for i := range caps.ABIs {
		cand := &caps.ABIs[i]
		if protocol.MisterShellABIServes(cand.ID, int64(cand.Major), int64(cand.Minor),
			desc.ABI.ID, desc.ABI.Major, desc.ABI.Minor) {
			matched = cand
			break
		}
	}
	if matched == nil {
		return nil, &ErrorPayload{
			Code:    "unsupported_abi",
			Message: fmt.Sprintf("ABI %s %d.%d unsupported", desc.ABI.ID, desc.ABI.Major, desc.ABI.Minor),
			Phase:   "compatibility",
		}
	}
	var active []Interface
	for _, declared := range desc.Interfaces {
		var found *Interface
		for i := range matched.Interfaces {
			sup := &matched.Interfaces[i]
			if sup.ID == declared.ID && int64(sup.Major) == declared.Major && int64(sup.Minor) == declared.Minor {
				found = sup
				break
			}
		}
		if found == nil {
			if declared.Required {
				return nil, &ErrorPayload{
					Code:    "unsupported_interface",
					Message: fmt.Sprintf("required interface %s %d.%d unsupported", declared.ID, declared.Major, declared.Minor),
					Phase:   "compatibility",
				}
			}
			continue
		}
		active = append(active, *found)
	}
	sort.Slice(active, func(i, j int) bool { return active[i].ID < active[j].ID })
	return active, nil
}

func validPackageRequest(pkgPath, pkgID string) bool {
	return pkgPath != "" && filepath.IsAbs(pkgPath) && !strings.ContainsRune(pkgPath, 0) &&
		protocol.ValidateDigest(pkgID) == nil
}

// InspectCore validates and checks compatibility for a staged DE25 MiSTer shell package.
func (e *Engine) InspectCore(req Request) Response {
	if !validPackageRequest(req.PackagePath, req.PackageID) {
		return e.errorResponse("invalid_request", "inspect_core requires absolute package_path and sha256 package_id", "request")
	}
	insp, err := e.cfg.InspectPackage(req.PackagePath)
	if err != nil {
		return e.errorResponse("invalid_package", fmt.Sprintf("inspect package: %v", err), "admission")
	}
	if insp.PackageID != req.PackageID {
		return e.errorResponse("invalid_package", fmt.Sprintf("package_id mismatch: got %s, want %s", insp.PackageID, req.PackageID), "admission")
	}
	_, compatErr := checkPackageCompatibility(insp.Descriptor, defaultCapabilities())
	e.mu.Lock()
	defer e.mu.Unlock()
	resp := e.snapshotLocked(nil)
	resp.InspectedPackage = &Inspection{
		PackageID:          insp.PackageID,
		Descriptor:         insp.Descriptor,
		PersistenceLayout:  nil,
		Compatible:         compatErr == nil,
		CompatibilityError: compatErr,
	}
	return resp
}

// LoadCore inspects, verifies payload digest, programs the FPGA overlay, opens
// and starts the MiSTer shell session, and publishes the active package state.
func (e *Engine) LoadCore(ctx context.Context, req Request) (result Response) {
	if !validPackageRequest(req.PackagePath, req.PackageID) {
		return e.errorResponse("invalid_request", "load_core requires absolute package_path and sha256 package_id", "request")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rebootRequired {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "idle_failed",
			Message: "runtime requires reboot before loading another core",
			Phase:   "recovery",
		})
	}
	if e.hasActiveBitmap {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "busy",
			Message: "stop the active runtime session before loading a core",
			Phase:   "request",
		})
	}
	insp, err := e.cfg.InspectPackage(req.PackagePath)
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_package",
			Message: fmt.Sprintf("inspect package: %v", err),
			Phase:   "admission",
		})
	}
	if insp.PackageID != req.PackageID {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_package",
			Message: fmt.Sprintf("package_id mismatch: got %s, want %s", insp.PackageID, req.PackageID),
			Phase:   "admission",
		})
	}
	activeIfaces, compatErr := checkPackageCompatibility(insp.Descriptor, defaultCapabilities())
	if compatErr != nil {
		return e.snapshotLocked(compatErr)
	}
	payloadPath := filepath.Join(req.PackagePath, insp.Descriptor.Payload.File)
	rbf, err := e.readFileBounded(payloadPath, int64(e.cfg.MaxFirmwareBytes))
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "missing_media",
			Message: fmt.Sprintf("read payload %q: %v", payloadPath, err),
			Phase:   "admission",
		})
	}
	if int64(len(rbf)) != insp.Descriptor.Payload.Size || len(rbf) == 0 || len(rbf) > e.cfg.MaxFirmwareBytes {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "corrupt_data",
			Message: fmt.Sprintf("payload size %d != descriptor %d", len(rbf), insp.Descriptor.Payload.Size),
			Phase:   "admission",
		})
	}
	sum := sha256.Sum256(rbf)
	if hex.EncodeToString(sum[:]) != insp.Descriptor.Payload.SHA256 {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "corrupt_data",
			Message: "payload sha256 mismatch",
			Phase:   "admission",
		})
	}
	if e.cfg.BuildOverlay == nil && e.cfg.BuildShellOverlay == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "unsupported_interface",
			Message: "overlay builder not configured",
			Phase:   "programming",
		})
	}
	var dtbo []byte
	if e.cfg.BuildShellOverlay != nil {
		dtbo, err = e.cfg.BuildShellOverlay(insp.Descriptor)
	} else {
		dtbo, err = e.cfg.BuildOverlay()
	}
	if err != nil || len(dtbo) == 0 {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "program_failed",
			Message: fmt.Sprintf("build overlay: %v", err),
			Phase:   "programming",
		})
	}
	if e.idleDisplay != nil {
		if err := e.releaseMenuLocked(); err != nil {
			return e.menuFailureLocked(err)
		}
		// Once the launcher has released its grant, a rejected load must
		// restore MENU before reporting an idle runtime to the agent.
		defer func() {
			if result.OK || e.rebootRequired || e.activeOverlay != "" {
				return
			}
			recovery, cancel := context.WithTimeout(context.Background(), defaultLeaseTimeout)
			defer cancel()
			if menu := e.bootMenuLocked(recovery); !menu.OK {
				result = menu
			} else {
				result = e.snapshotLocked(result.Error)
			}
		}()
	}
	leaseCtx, leaseCancel := context.WithTimeout(ctx, defaultLeaseTimeout)
	defer leaseCancel()
	if err := e.cfg.FPGA.AcquireLease(leaseCtx); err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "busy",
			Message: fmt.Sprintf("acquire FPGA lease: %v", err),
			Phase:   "programming",
		})
	}
	if err := e.cfg.FPGA.StageFirmware(e.cfg.FirmwareName, rbf); err != nil {
		_ = e.cfg.FPGA.ReleaseLease()
		return e.snapshotLocked(&ErrorPayload{
			Code:    "program_failed",
			Message: fmt.Sprintf("stage firmware: %v", err),
			Phase:   "programming",
		})
	}
	if err := e.cfg.FPGA.ApplyOverlay(e.cfg.OverlayName, dtbo); err != nil {
		return e.rollbackLocked("program_failed", fmt.Sprintf("apply overlay: %v", err), "programming")
	}
	state, err := e.cfg.FPGA.State()
	if err != nil || strings.TrimSpace(state) != "operating" {
		return e.rollbackLocked("program_failed", fmt.Sprintf("fpga_manager state=%q err=%v", state, err), "programming")
	}
	var shell ShellSession
	if e.cfg.OpenShell != nil {
		shell, err = e.cfg.OpenShell(ctx)
		if err != nil {
			return e.rollbackLocked("core_mismatch", fmt.Sprintf("open MiSTer shell: %v", err), "identity")
		}
		if shell != nil {
			if e.cfg.StartArcadeDisplay != nil && (protocol.DeclaresArcadeRotation(insp.Descriptor) || insp.Descriptor.Core.ID == "mister.megadrive") {
				display, err := e.cfg.StartArcadeDisplay(ctx, shell)
				if err != nil {
					_ = shell.Quiesce(ctx)
					return e.rollbackLocked("io_failed", fmt.Sprintf("start arcade: %v", err), "video")
				}
				e.bindDisplayLocked(display)
			} else if err := shell.Start(ctx); err != nil {
				_ = shell.Quiesce(ctx)
				return e.rollbackLocked("io_failed", fmt.Sprintf("start MiSTer shell: %v", err), "lifecycle")
			}
		}
	}
	coreID := insp.Descriptor.Core.ID
	e.activeOverlay = e.cfg.OverlayName
	e.hasActiveBitmap = true
	e.shell = shell
	e.resetInputLocked()
	e.activeCore = &coreID
	e.activeInterfaces = activeIfaces
	e.mediaUnits = nil
	e.activePackage = &ActivePackage{
		PackageID:       insp.PackageID,
		Descriptor:      insp.Descriptor,
		PersistenceMode: "volatile",
		Observed:        ObservedIdentity{},
	}
	e.generation++
	e.state = "running_development"
	e.execution = "development"
	e.lastError = nil
	return e.snapshotLocked(nil)
}

func (e *Engine) checkActiveBindingLocked(pkgID string, gen uint64, phase string) *ErrorPayload {
	if e.state != "running_development" || e.shell == nil || e.activePackage == nil {
		return &ErrorPayload{
			Code:    "invalid_request",
			Message: "no active MiSTer shell core session",
			Phase:   phase,
		}
	}
	if pkgID == "" || pkgID != e.activePackage.PackageID {
		return &ErrorPayload{
			Code:    "stale_revision",
			Message: "active package mismatch",
			Phase:   phase,
		}
	}
	if gen == 0 || gen != e.generation {
		return &ErrorPayload{
			Code:    "stale_revision",
			Message: "generation mismatch",
			Phase:   phase,
		}
	}
	return nil
}

var (
	errNotRegularFile = errors.New("not a regular file")
	errFileSizeLimit  = errors.New("file size outside allowed range")
)

func readRegularFileBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q", errNotRegularFile, path)
	}
	if info.Size() <= 0 || info.Size() > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes (limit %d)", errFileSizeLimit, info.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) == 0 || int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes (limit %d)", errFileSizeLimit, len(data), maxBytes)
	}
	return data, nil
}

func (e *Engine) readFileBounded(path string, maxBytes int64) ([]byte, error) {
	if e.cfg.ReadFile != nil {
		return e.cfg.ReadFile(path)
	}
	return readRegularFileBounded(path, maxBytes)
}

func mapReadMediaError(path string, err error) *ErrorPayload {
	if errors.Is(err, errNotRegularFile) || errors.Is(err, errFileSizeLimit) {
		return &ErrorPayload{
			Code:    "invalid_request",
			Message: fmt.Sprintf("read media %q: %v", path, err),
			Phase:   "media_data",
		}
	}
	return &ErrorPayload{
		Code:    "missing_media",
		Message: fmt.Sprintf("read media %q: %v", path, err),
		Phase:   "media_data",
	}
}

func validMediaPath(path string) bool {
	return path != "" && len(path) <= maxPathBytes && filepath.IsAbs(path) && !strings.ContainsRune(path, 0)
}

func mediaSizeLimit(coreID string) int64 {
	switch coreID {
	case mistershell.NeoGeoCoreID:
		return int64(mistershell.NeoGeoMaximumBytes)
	case mistershell.N64CoreID:
		return int64(mistershell.N64MaximumBytes)
	default:
		return int64(maxMediaBytes)
	}
}

func (e *Engine) loadMediaBytesLocked(ctx context.Context, coreID string, data []byte, ext string) *ErrorPayload {
	switch {
	case mistershell.IsArcadeStream(data):
		if err := e.shell.LoadArcade(ctx, data, nil); err != nil {
			return &ErrorPayload{
				Code:    "io_failed",
				Message: fmt.Sprintf("load arcade: %v", err),
				Phase:   "media_data",
			}
		}
		if display, ok := e.arcadeDisplay.(ArcadeSession); ok {
			display.RefreshTurn()
		}
		return nil
	case coreID == mistershell.NeoGeoCoreID:
		if err := e.shell.LoadNeoGeo(ctx, data); err != nil {
			return &ErrorPayload{
				Code:    "io_failed",
				Message: fmt.Sprintf("load neo geo: %v", err),
				Phase:   "media_data",
			}
		}
		return nil
	case coreID == mistershell.N64CoreID:
		cart, err := mistershell.ParseCartridgeLimit(data, 64<<20)
		if err != nil {
			return &ErrorPayload{
				Code:    "invalid_request",
				Message: fmt.Sprintf("parse N64 cartridge: %v", err),
				Phase:   "media_data",
			}
		}
		if _, err := e.shell.LoadN64(ctx, cart, ext, nil); err != nil {
			return &ErrorPayload{
				Code:    "io_failed",
				Message: fmt.Sprintf("load N64: %v", err),
				Phase:   "media_data",
			}
		}
		return nil
	default:
		cart, err := mistershell.ParseCartridge(data)
		if err != nil {
			return &ErrorPayload{
				Code:    "invalid_request",
				Message: fmt.Sprintf("parse cartridge: %v", err),
				Phase:   "media_data",
			}
		}
		if err := e.shell.LoadCartridge(ctx, cart, ext, nil); err != nil {
			return &ErrorPayload{
				Code:    "io_failed",
				Message: fmt.Sprintf("load media: %v", err),
				Phase:   "media_data",
			}
		}
		return nil
	}
}

// LoadMedia reads a staged media file and delivers it to the active MiSTer
// shell session, matching Protocol-2 load_media (optional binding).
func (e *Engine) LoadMedia(ctx context.Context, req Request) Response {
	if !validMediaPath(req.Path) {
		return e.errorResponse("invalid_request", "load_media requires absolute path of at most 4095 bytes", "media_data")
	}
	bound := req.ExpectedPackageID != "" || req.ExpectedGeneration != 0
	e.mu.Lock()
	defer e.mu.Unlock()
	if bound {
		if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "media_data"); err != nil {
			return e.snapshotLocked(err)
		}
	} else if e.state != "running_development" || e.shell == nil || e.activePackage == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: "no active MiSTer shell core session",
			Phase:   "media_data",
		})
	}
	coreID := e.activePackage.Descriptor.Core.ID
	limit := mediaSizeLimit(coreID)
	data, err := e.readFileBounded(req.Path, limit)
	if err != nil {
		return e.snapshotLocked(mapReadMediaError(req.Path, err))
	}
	if int64(len(data)) == 0 || int64(len(data)) > limit {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: fmt.Sprintf("media size %d outside 1..%d bytes for %s", len(data), limit, coreID),
			Phase:   "media_data",
		})
	}
	return e.snapshotLocked(e.loadMediaBytesLocked(ctx, coreID, data, req.Extension))
}

// LoadMediaStream reads a staged media stream file, verifies size, and delivers
// it to the active MiSTer shell session.
func (e *Engine) LoadMediaStream(ctx context.Context, req Request) Response {
	if !validMediaPath(req.Path) || req.Size <= 0 {
		return e.errorResponse("invalid_request", "load_media_stream requires absolute path and positive size", "media_data")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "media_data"); err != nil {
		return e.snapshotLocked(err)
	}
	coreID := e.activePackage.Descriptor.Core.ID
	limit := mediaSizeLimit(coreID)
	if req.Size > limit {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: fmt.Sprintf("media stream size %d exceeds %d-byte limit for %s", req.Size, limit, coreID),
			Phase:   "media_data",
		})
	}
	data, err := e.readFileBounded(req.Path, limit)
	if err != nil {
		return e.snapshotLocked(mapReadMediaError(req.Path, err))
	}
	if int64(len(data)) != req.Size {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "corrupt_data",
			Message: fmt.Sprintf("media stream size %d != expected %d", len(data), req.Size),
			Phase:   "media_data",
		})
	}
	return e.snapshotLocked(e.loadMediaBytesLocked(ctx, coreID, data, req.Extension))
}

// ClearMedia validates the active binding and rejects clear_media for MiSTer
// shell sessions, which have no core-side eject command.
func (e *Engine) ClearMedia(ctx context.Context, req Request) Response {
	_ = ctx
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "request"); err != nil {
		return e.snapshotLocked(err)
	}
	return e.snapshotLocked(&ErrorPayload{
		Code:    "unsupported_interface",
		Message: "MiSTer shell cores do not support live media eject via clear_media",
		Phase:   "request",
	})
}

// ReplaceLiveMedia validates the active binding, reads a replacement media file,
// stops any active disc worker, and delivers the new media to the active shell.
func (e *Engine) ReplaceLiveMedia(ctx context.Context, req Request) Response {
	if !validMediaPath(req.Path) {
		return e.errorResponse("invalid_request", "replace_live_media requires absolute path of at most 4095 bytes", "media_data")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "media_data"); err != nil {
		return e.snapshotLocked(err)
	}
	if e.shell == nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "unsupported_interface",
			Message: "active core does not support replace_live_media",
			Phase:   "media_data",
		})
	}
	coreID := e.activePackage.Descriptor.Core.ID
	limit := mediaSizeLimit(coreID)
	data, err := e.readFileBounded(req.Path, limit)
	if err != nil {
		return e.snapshotLocked(mapReadMediaError(req.Path, err))
	}
	if int64(len(data)) == 0 || int64(len(data)) > limit {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: fmt.Sprintf("media size %d outside 1..%d bytes for %s", len(data), limit, coreID),
			Phase:   "media_data",
		})
	}
	e.shell.StopDisc()
	ext := req.Extension
	if ext == "" {
		ext = filepath.Ext(req.Path)
	}
	return e.snapshotLocked(e.loadMediaBytesLocked(ctx, coreID, data, ext))
}

// CoreOptions returns the active MiSTer shell core's live option menu.
func (e *Engine) CoreOptions(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "request"); err != nil {
		return e.snapshotLocked(err)
	}
	opts, err := e.shell.CoreOptions(ctx)
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "io_failed",
			Message: fmt.Sprintf("read core options: %v", err),
			Phase:   "request",
		})
	}
	if opts == nil {
		opts = []protocol.CoreOption{}
	}
	resp := e.snapshotLocked(nil)
	resp.CoreOptions = &opts
	return resp
}

// SetCoreOption updates one option by ID on the active MiSTer shell core.
func (e *Engine) SetCoreOption(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkActiveBindingLocked(req.ExpectedPackageID, req.ExpectedGeneration, "request"); err != nil {
		return e.snapshotLocked(err)
	}
	opts, err := e.shell.SetCoreOption(ctx, req.ID, req.Value)
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{
			Code:    "invalid_request",
			Message: fmt.Sprintf("set core option %d=%d: %v", req.ID, req.Value, err),
			Phase:   "request",
		})
	}
	if opts == nil {
		opts = []protocol.CoreOption{}
	}
	resp := e.snapshotLocked(nil)
	resp.CoreOptions = &opts
	return resp
}
