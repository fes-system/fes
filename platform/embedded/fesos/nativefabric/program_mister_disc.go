// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/protocol"
)

// MisterDirectSystem returns the bound optical/32X platform for the running
// MiSTer shell session (psx, segacd, or 32x), or empty when none is mounted.
func (s *ProgramService) MisterDirectSystem() protocol.System {
	if s == nil || s.state == nil {
		return ""
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State != ProgramRunning {
		return ""
	}
	return p.misterDirectSystem
}

func (p *programService) loadMisterBackupLocked(ctx context.Context, id protocol.MediaRecordIdentity, layout string, blank func() []byte) (data []byte, rev string, err error) {
	if p.store == nil {
		return blank(), protocol.MediaRecordAbsent, nil
	}
	unlock := p.lockSharedStorage()
	defer unlock()
	if fErr := p.flushPendingPersistenceLocked(ctx); fErr != nil && p.hasPendingMediaCaptureFor(id) {
		return nil, "", fErr
	}
	payload, existingRev, present, lErr := p.store.LoadMediaRecord(ctx, id, layout)
	if lErr != nil {
		return nil, "", lErr
	}
	if !present {
		return blank(), protocol.MediaRecordAbsent, nil
	}
	return payload, existingRev, nil
}

func (s *ProgramService) loadMisterPceCdDisc(
	ctx context.Context,
	session ProgramSession,
	bios []byte,
	disc *mistershell.PceCd,
	binding protocol.DevelopmentMediaBinding,
	cleanup func(),
) (result error) {
	ownedCleanup := cleanup
	defer func() {
		if ownedCleanup != nil {
			ownedCleanup()
		}
	}()
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || view.Identity.CoreID != protocol.MisterFesPCECore || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	if p.misterDirectSystem != "" || m.HasActiveDisc() {
		return fmt.Errorf("%w: media already loaded", computer.ErrArgument)
	}
	if binding.GameID == "" || binding.BaseMediaID == "" {
		return fmt.Errorf("%w: PC Engine CD requires a bound library disc", computer.ErrArgument)
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := m.LoadPceDisc(bounded, bios, disc); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	p.misterDiscCleanup = ownedCleanup
	ownedCleanup = nil
	p.viewMu.Lock()
	p.misterDirectSystem = protocol.PceCDPlatform
	p.mediaUnits[0] = programMediaUnitState{
		mounted:    true,
		bytes:      int(disc.Size()),
		sha256:     binding.BaseMediaID,
		baseSHA256: binding.BaseMediaID,
	}
	p.viewMu.Unlock()
	return nil
}

func (s *ProgramService) loadMisterPsxDisc(
	ctx context.Context,
	session ProgramSession,
	bios []byte,
	disc *mistershell.RawCDFile,
	binding protocol.DevelopmentMediaBinding,
	cleanup func(),
) (result error) {
	ownedCleanup := cleanup
	defer func() {
		if ownedCleanup != nil {
			ownedCleanup()
		}
	}()
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || view.Identity.CoreID != protocol.MisterPsxCore || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	if p.misterDirectSystem != "" || m.HasActiveDisc() {
		return fmt.Errorf("%w: media already loaded", computer.ErrArgument)
	}
	if binding.GameID == "" || binding.BaseMediaID == "" {
		return fmt.Errorf("%w: PSX requires a bound library disc", computer.ErrArgument)
	}
	id := protocol.MediaRecordIdentity{
		CoreID:      view.Identity.CoreID,
		GameID:      binding.GameID,
		BaseMediaID: binding.BaseMediaID,
		Unit:        0,
	}
	card, rev, err := p.loadMisterBackupLocked(ctx, id, packagestore.LayoutPsxMemcard, mistershell.PsxBlankMemcard)
	if err != nil {
		return err
	}
	next := p.settings
	var resolve mistershell.OptionResolver
	if next.target.CoreID != "" {
		next.target.GameID, next.target.Title = binding.GameID, binding.GameID
		resolve = next.resolveMisterOptions
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := m.LoadPsxDisc(bounded, bios, disc, card, resolve); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	p.settings = next
	if p.settings.target.CoreID != "" {
		if err := p.applyMisterOptions(bounded, m, view.Identity.PackageID, true); err != nil {
			m.StopDisc()
			return p.fail(err)
		}
	}
	initial := make([]byte, len(card))
	copy(initial, card)
	p.misterDiscCleanup = ownedCleanup
	ownedCleanup = nil
	p.misterBackupID = id
	p.misterBackupLayout = packagestore.LayoutPsxMemcard
	p.misterBackupRev = rev
	p.misterBackupInitial = initial
	p.viewMu.Lock()
	if p.settings.target.CoreID != "" {
		p.optionLibrary.last, p.optionLibrary.lastPkg = p.settings.target, view.Identity.PackageID
	}
	// Leave p.mediaUnits[0].mounted false so Tenfoot desktopDrives() renders
	// the mounted disc badge from wire["media_system"].
	p.misterDirectSystem = protocol.PsxPlatform
	p.view = view
	p.viewMu.Unlock()
	return nil
}

func (s *ProgramService) loadMisterMegaCdDisc(
	ctx context.Context,
	session ProgramSession,
	bios []byte,
	disc *mistershell.RawCDFile,
	binding protocol.DevelopmentMediaBinding,
	cleanup func(),
) (result error) {
	ownedCleanup := cleanup
	defer func() {
		if ownedCleanup != nil {
			ownedCleanup()
		}
	}()
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || view.Identity.CoreID != protocol.MisterMegaCDCore || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	if p.misterDirectSystem != "" || m.HasActiveDisc() {
		return fmt.Errorf("%w: media already loaded", computer.ErrArgument)
	}
	if binding.GameID == "" || binding.BaseMediaID == "" {
		return fmt.Errorf("%w: Sega CD requires a bound library disc", computer.ErrArgument)
	}
	id := protocol.MediaRecordIdentity{
		CoreID:      view.Identity.CoreID,
		GameID:      binding.GameID,
		BaseMediaID: binding.BaseMediaID,
		Unit:        0,
	}
	backup, rev, err := p.loadMisterBackupLocked(ctx, id, packagestore.LayoutMegaCdBram, mistershell.MegaCdBlankBackup)
	if err != nil {
		return err
	}
	next := p.settings
	var resolve mistershell.OptionResolver
	if next.target.CoreID != "" {
		next.target.GameID, next.target.Title = binding.GameID, binding.GameID
		resolve = next.resolveMisterOptions
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := m.LoadMegaCd(bounded, bios, disc, backup, resolve); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	p.settings = next
	if p.settings.target.CoreID != "" {
		if err := p.applyMisterOptions(bounded, m, view.Identity.PackageID, true); err != nil {
			m.StopDisc()
			return p.fail(err)
		}
	}
	initial := make([]byte, len(backup))
	copy(initial, backup)
	p.misterDiscCleanup = ownedCleanup
	ownedCleanup = nil
	p.misterBackupID = id
	p.misterBackupLayout = packagestore.LayoutMegaCdBram
	p.misterBackupRev = rev
	p.misterBackupInitial = initial
	p.viewMu.Lock()
	if p.settings.target.CoreID != "" {
		p.optionLibrary.last, p.optionLibrary.lastPkg = p.settings.target, view.Identity.PackageID
	}
	p.misterDirectSystem = protocol.MegaCDPlatform
	p.view = view
	p.viewMu.Unlock()
	return nil
}

func (s *ProgramService) loadMister32XCartridge(
	ctx context.Context,
	session ProgramSession,
	data []byte,
	binding protocol.DevelopmentMediaBinding,
) (result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	m := p.computer.MisterShell()
	cps := buildCorePackageStatus(s, view)
	if m == nil || view.Identity.CoreID != protocol.MisterMegaCDCore || !protocol.DevelopmentMediaCapable(cps) {
		return computer.ErrArgument
	}
	if p.misterDirectSystem != "" || m.HasActiveDisc() {
		return fmt.Errorf("%w: media already loaded", computer.ErrArgument)
	}
	next := p.settings
	var resolve mistershell.OptionResolver
	if next.target.CoreID != "" {
		next.target.GameID, next.target.Title = binding.GameID, binding.GameID
		resolve = next.resolveMisterOptions
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := m.Load32XCartridge(bounded, data, binding.BaseMediaID, resolve); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		return p.fail(err)
	}
	p.settings = next
	if p.settings.target.CoreID != "" {
		if err := p.applyMisterOptions(bounded, m, view.Identity.PackageID, true); err != nil {
			return p.fail(err)
		}
	}
	p.viewMu.Lock()
	if p.settings.target.CoreID != "" {
		p.optionLibrary.last, p.optionLibrary.lastPkg = p.settings.target, view.Identity.PackageID
	}
	p.misterDirectSystem = protocol.Sega32XPlatform
	p.view = view
	p.viewMu.Unlock()
	return nil
}

func (t programTarget) DiscImage(ctx context.Context, source string) (protocol.DiskImageStatus, *protocol.APIError) {
	if protocol.ValidateDigest(source) != nil {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "disc source is invalid", Phase: "request"}
	}
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.DiskImageStatus{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := store.ProbeDiscImage(ctx, source)
	if err != nil {
		return protocol.DiskImageStatus{}, apiErrorFromStore(err, "")
	}
	return st, nil
}

func (t controllableProgramTarget) StageDiscImage(ctx context.Context, source string, size int64, body io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	if protocol.ValidateDigest(source) != nil || !protocol.AdmitDiscImageSize(size) || body == nil {
		return protocol.DiskImageStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "disc image upload is invalid", Phase: "request"}
	}
	releaseBulk := t.service.BeginBulkTransfer()
	defer releaseBulk()
	store, unlock, storeErr := t.lockLibraryStore()
	if storeErr != nil {
		return protocol.DiskImageStatus{}, storeErr
	}
	defer unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := store.StageDiscImage(ctx, source, size, body)
	if err != nil {
		return protocol.DiskImageStatus{}, apiErrorFromStore(err, protocol.DiskImageStorageFullMessage)
	}
	return st, nil
}
