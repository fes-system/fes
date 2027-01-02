// SPDX-License-Identifier: GPL-3.0-or-later
package de25engine

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/linux/de25/fpgamgr"
)

//go:embed menu.interfaces
var menuInterfaces string

func (e *Engine) bindDisplayLocked(display ArcadeDisplay) {
	e.displayEpoch++
	e.arcadeDisplay = display
	e.frames.focus = "machine"
}

func (e *Engine) menuFailureLocked(err error) Response {
	e.rebootRequired = true
	e.state = "reboot_required"
	e.execution = "none"
	e.lastError = &ErrorPayload{Code: "idle_failed", Phase: "recovery", Message: err.Error()}
	return e.snapshotLocked(e.lastError)
}

// BootMenu admits the factory selection independently of development packages.
func (e *Engine) BootMenu(ctx context.Context) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.activeOverlay != "" || e.hasActiveBitmap || e.rebootRequired {
		return e.snapshotLocked(&ErrorPayload{Code: "busy", Message: "FPGA already owned", Phase: "menu"})
	}
	return e.bootMenuLocked(ctx)
}

func (e *Engine) bootMenuLocked(ctx context.Context) Response {
	if e.cfg.MenuPath == "" && e.cfg.MenuID == "" {
		return e.snapshotLocked(nil)
	}
	if !validPackageRequest(e.cfg.MenuPath, e.cfg.MenuID) || e.cfg.StartMenu == nil {
		return e.menuFailureLocked(errors.New("invalid menu selection"))
	}
	pkg, err := e.cfg.InspectPackage(e.cfg.MenuPath)
	if err != nil {
		return e.menuFailureLocked(err)
	}
	if pkg.PackageID != e.cfg.MenuID {
		return e.menuFailureLocked(errors.New("menu package identity mismatch"))
	}
	if err = runtimeadmission.CheckDE25MenuContract(pkg.Descriptor); err != nil {
		return e.menuFailureLocked(err)
	}
	supported := strings.Fields(menuInterfaces)
	if len(supported) != len(pkg.Descriptor.Interfaces) {
		return e.menuFailureLocked(errors.New("menu interface count differs"))
	}
	for _, iface := range pkg.Descriptor.Interfaces {
		if !slices.Contains(supported, fmt.Sprintf("%s=%d.%d", iface.ID, iface.Major, iface.Minor)) {
			return e.menuFailureLocked(fmt.Errorf("unsupported menu interface %s", iface.ID))
		}
	}
	payload := pkg.Descriptor.Payload
	data, err := e.readFileBounded(filepath.Join(e.cfg.MenuPath, payload.File), int64(e.cfg.MaxFirmwareBytes))
	if err != nil {
		return e.menuFailureLocked(err)
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != payload.Size || hex.EncodeToString(digest[:]) != payload.SHA256 {
		return e.menuFailureLocked(errors.New("menu payload identity mismatch"))
	}
	dtbo, err := fpgamgr.BuildOverlay(fpgamgr.ProfileAllocatedScanout)
	if err != nil {
		return e.menuFailureLocked(err)
	}
	if err = e.cfg.FPGA.AcquireLease(ctx); err != nil {
		return e.menuFailureLocked(err)
	}
	if err = e.cfg.FPGA.StageFirmware(e.cfg.FirmwareName, data); err != nil {
		return e.menuFailureLocked(errors.Join(err, e.cfg.FPGA.ReleaseLease()))
	}
	if err = e.cfg.FPGA.ApplyOverlay(e.cfg.OverlayName, dtbo); err != nil {
		return e.rollbackLocked("idle_failed", err.Error(), "recovery")
	}
	e.activeOverlay = e.cfg.OverlayName
	state, err := e.cfg.FPGA.State()
	if err != nil || strings.TrimSpace(state) != "operating" {
		return e.menuFailureLocked(errors.Join(fmt.Errorf("menu state %q: %v", state, err), e.releaseMenuLocked()))
	}
	display, err := e.cfg.StartMenu(ctx)
	if err != nil {
		return e.menuFailureLocked(errors.Join(err, e.releaseMenuLocked()))
	}
	e.bindDisplayLocked(display)
	e.idleDisplay = display
	e.frames.visible = true
	return e.snapshotLocked(nil)
}

func (e *Engine) releaseMenuLocked() error {
	if err := e.closeDisplayLocked(); err != nil {
		return err
	}
	if err := e.cfg.FPGA.RemoveOverlay(e.activeOverlay); err != nil {
		return err
	}
	e.activeOverlay = ""
	return e.cfg.FPGA.ReleaseLease()
}
