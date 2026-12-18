// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/atapaged"
	"github.com/fes-system/fes/platform/embedded/tamago/atapicd"
	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/computer"
	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/tamago/hpswindow"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/sources/software/protocol"
)

type programMediaUnitState struct {
	mounted        bool
	writeProtected bool
	format         string
	bytes          int
	sha256         string
	baseSHA256     string
}

// ProgramMediaUnit describes an actively mounted media slot on a running core.
type ProgramMediaUnit struct {
	Unit    uint8  `json:"unit"`
	Mounted bool   `json:"mounted"`
	Format  string `json:"format,omitempty"`
	Bytes   int    `json:"bytes,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

// SetHPSWindowOpener configures the trusted platform opener used when a launched
// DE25 standard core declares fes.fabric.de25-hps-window.
func (s *ProgramService) SetHPSWindowOpener(opener func(ctx context.Context, generation uint64, span uint64) (*hpswindow.Window, error)) error {
	p, view, err := s.begin(context.Background())
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if view.State != ProgramReady || p.closed {
		return ErrProgramSession
	}
	p.hpsWindowOpen = opener
	return nil
}

// SetWallClock configures the wall-clock provider used for cores declaring
// fes.rtc.wall-clock.
func (s *ProgramService) SetWallClock(now func() time.Time) error {
	p, view, err := s.begin(context.Background())
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if view.State != ProgramReady || p.closed {
		return ErrProgramSession
	}
	p.wallClockNow = now
	return nil
}

// MediaUnits returns the live media unit status snapshot for the running session.
func (s *ProgramService) MediaUnits() []ProgramMediaUnit {
	if s == nil || s.state == nil {
		return nil
	}
	p := s.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	if p.view.State != ProgramRunning {
		return nil
	}
	out := make([]ProgramMediaUnit, 0, len(p.mediaUnits))
	for u := uint8(0); u < uint8(len(p.mediaUnits)); u++ {
		st := p.mediaUnits[u]
		if !st.mounted {
			continue
		}
		out = append(out, ProgramMediaUnit{
			Unit:    u,
			Mounted: true,
			Format:  st.format,
			Bytes:   st.bytes,
			SHA256:  st.sha256,
		})
	}
	return out
}

func (p *programService) sanitizeSaveID(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw) && b.Len() < 24; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "core"
	}
	return b.String()
}

func (p *programService) machineSaveKey(id fabricmodel.PackageIdentity) string {
	core := p.sanitizeSaveID(id.CoreID)
	pkg := id.PackageID
	if len(pkg) > 12 {
		pkg = pkg[:12]
	}
	return fmt.Sprintf("W_%s_%s", core, pkg)
}

func (p *programService) mediaSaveKey(id fabricmodel.PackageIdentity, unit uint8, baseSHA256 string) string {
	core := p.sanitizeSaveID(id.CoreID)
	sum := sha256.Sum256([]byte(fmt.Sprintf("v1|%d|%s|%s|%s", unit, id.CoreID, id.PackageID, baseSHA256)))
	return fmt.Sprintf("M%d_%s_%x", unit, core, sum[:8])
}

func standardMediaTransferBudget(format string, size int, step time.Duration) (time.Duration, error) {
	if step <= 0 {
		return 0, computer.ErrLimit
	}
	switch format {
	case "":
		return computer.TapeTransferBudget(size, step)
	case packagestore.SpectrumTapeFormat:
		return computer.SpectrumTapeTransferBudget(size, step)
	case packagestore.SpectrumFullTapeFormat, packagestore.SpectrumSnapshotFormat:
		return computer.SpectrumTapeFullBudget(size, step)
	case packagestore.SpectrumDiskFormat:
		return computer.SpectrumDiskTransferBudget(size, step)
	case packagestore.AtariStFloppyFormat:
		return computer.AtariStFloppyTransferBudget(size, step)
	case packagestore.PcxtFloppyFormat:
		return computer.PcxtFloppyTransferBudget(size, step)
	case packagestore.PcFloppyFormat:
		if size <= 0 {
			return 0, computer.ErrArgument
		}
		return 30 * time.Second, nil
	case packagestore.C64DiskFormat:
		return computer.C64DiskTransferBudget(size, step)
	default:
		if size <= 0 {
			return 0, computer.ErrArgument
		}
		chunks := size/512 + 1
		budget := time.Duration(chunks)*step + 5*step
		if budget > 30*time.Second {
			budget = 30 * time.Second
		}
		return budget, nil
	}
}

func (p *programService) setupStandardCore(
	ctx context.Context,
	controlDeadline time.Time,
	c *computer.Computer,
	program *selectedProgram,
	o *ProgramFetchObservation,
	last *time.Time,
	check func() error,
	sample func(*computer.FetchActivity) error,
) error {
	if err := check(); err != nil {
		return err
	}
	caps := c.Capabilities()
	if program.hasHPSWindow {
		if p.hpsWindowOpen == nil {
			return errors.New("native program service: HPS window opener required for DE25 standard core")
		}
		win, err := p.hpsWindowOpen(ctx, o.Generation, uint64(cg.FesDe25HpsWindowSpan))
		if err != nil {
			return err
		}
		p.window = win
		span := min(win.Config().Span, uint64(64<<10))
		if err := win.ZeroGuestMemory(0, span); err != nil {
			return err
		}
	}

	now := p.limits.Now()
	if p.wallClockNow != nil {
		now = p.wallClockNow()
	}
	if caps&cg.FesComputerCapabilityRtcWallClock != 0 {
		if err := c.SetWallClock(ctx, now); err != nil {
			return fmt.Errorf("wall-clock: %w", err)
		}
	}

	if !p.skipPersistence && caps&cg.FesComputerCapabilityPersistenceWords != 0 {
		var layout computer.DataLayout
		var defaults []uint16
		switch {
		case caps&cg.FesComputerCapabilityPcxtMachine != 0:
			layout = computer.PcxtMachineLayout
			defaults = computer.PcxtMachineDefaults()
		case caps&cg.FesComputerCapabilityPc386Machine != 0:
			layout = computer.Pc386MachineLayout
			defaults = computer.Pc386MachineDefaults()
		}
		if layout.WordCount > 0 {
			saveKey := p.machineSaveKey(program.identity)
			words := defaults
			if loaded, ok, loadErr := p.store.LoadMachineWords(ctx, saveKey, int(layout.WordCount)); loadErr == nil && ok {
				words = loaded
			} else if loadErr != nil && !errors.Is(loadErr, packagestore.ErrState) {
				return loadErr
			}
			if err := c.RestoreData(ctx, layout, words); err != nil {
				return fmt.Errorf("restore-data: %w", err)
			}
			p.dataLayout = layout
			p.dataSaveKey = saveKey
		}
	}

	if program.hasAtaPaged && program.media1Req.Format == packagestore.AtaDiskFormat {
		if p.window == nil {
			return errors.New("native program service: paged ATA requires an open HPS window")
		}
		baseImg, closer, err := p.store.OpenBaseImage(ctx, program.media1Req)
		if err != nil {
			return err
		}
		p.ataBaseCloser = closer
		ataKey := p.mediaSaveKey(program.identity, 1, program.media1Req.SHA256)
		ds, dsErr := p.store.OpenATADeltaStore(ctx, ataKey)
		if dsErr != nil && !errors.Is(dsErr, block.ErrReadOnly) && !errors.Is(dsErr, packagestore.ErrState) {
			return dsErr
		}
		sectors := uint32(program.media1Req.Size / int64(atapaged.SectorBytes))
		if ds != nil {
			committed, hasCommitted, loadErr := ds.LoadCommitted(ctx)
			if loadErr != nil {
				return loadErr
			}
			if hasCommitted && (committed.BaseSHA256 != program.media1Req.SHA256 || committed.Sectors != sectors) {
				return fmt.Errorf("native program service: ATA delta store base mismatch (got %q/%d want %q/%d)",
					committed.BaseSHA256, committed.Sectors, program.media1Req.SHA256, sectors)
			}
		}
		srv, err := atapaged.OpenFromWindow(p.window, baseImg, sectors, ds)
		if err != nil {
			return err
		}
		if err := srv.Start(context.Background()); err != nil {
			return err
		}
		p.ataServer = srv
		const heads = uint16(16)
		const spt = uint16(63)
		cyls := uint16(max(1, min(65535, sectors/uint32(heads*spt))))
		if err := c.CommitAtaDisk(ctx, sectors, cyls, heads, spt, 0, 0, controlDeadline); err != nil {
			return fmt.Errorf("commit-ata: %w", err)
		}
		if ds != nil {
			if saveErr := ds.SaveCommitted(ctx, atapaged.CommittedState{
				Sectors:         sectors,
				Cylinders:       cyls,
				Heads:           heads,
				SectorsPerTrack: spt,
				BaseSHA256:      program.media1Req.SHA256,
			}); saveErr != nil {
				return saveErr
			}
		}
		p.viewMu.Lock()
		p.mediaUnits[cg.FesComputerAtaDiskUnit] = programMediaUnitState{
			mounted:    true,
			format:     packagestore.AtaDiskFormat,
			bytes:      int(program.media1Req.Size),
			sha256:     program.media1Req.SHA256,
			baseSHA256: program.media1Req.SHA256,
		}
		p.viewMu.Unlock()
	}

	loadUnit := func(unit uint8, format, baseSHA string, image []byte, limit int64, isDisk bool) error {
		if len(image) == 0 {
			return nil
		}
		if baseSHA == "" {
			baseSHA = sha256HexBytes(image)
		}
		if !p.skipPersistence && limit > 0 {
			key := p.mediaSaveKey(program.identity, unit, baseSHA)
			if saved, ok, err := p.store.LoadSavedMedia(ctx, key, limit); err == nil && ok && len(saved) == len(image) {
				image = saved
			}
		}
		start := *last
		if err := loadUnitMedia(ctx, c, unit, format, image, controlDeadline, false); err != nil {
			return err
		}
		after := p.limits.Now()
		if after.Before(*last) {
			return computer.ErrLimit
		}
		if isDisk {
			o.DiskElapsedNS += int64(after.Sub(start))
		} else {
			o.TapeElapsedNS += int64(after.Sub(start))
		}
		*last = after
		p.viewMu.Lock()
		p.mediaUnits[unit] = programMediaUnitState{
			mounted:    true,
			format:     format,
			bytes:      len(image),
			sha256:     sha256HexBytes(image),
			baseSHA256: baseSHA,
		}
		p.viewMu.Unlock()
		return nil
	}

	if err := loadUnit(0, program.media0Format, program.media0BaseSHA, program.tape, int64(len(program.tape)), false); err != nil {
		return err
	}
	if len(program.disk) != 0 && program.media1Format == packagestore.PcFloppyFormat {
		driveUnit, ok := protocol.PcFloppyDrive(int64(len(program.disk)))
		if !ok {
			return fmt.Errorf("native fabric: invalid PC floppy size %d", len(program.disk))
		}
		if err := insertPCFloppyLocked(ctx, p, c, driveUnit, program.media1BaseSHA, program.disk, p.skipPersistence || p.store == nil, false, controlDeadline); err != nil {
			return err
		}
	} else if len(program.disk) != 0 && program.media1Format != packagestore.AtaDiskFormat && program.media1Format != packagestore.AtapiCdFormat {
		if err := loadUnit(1, program.media1Format, program.media1BaseSHA, program.disk, int64(len(program.disk)), true); err != nil {
			return err
		}
	}
	if caps&cg.FesComputerCapabilityMediaAtapiCd != 0 {
		if p.window == nil {
			return errors.New("native program service: ATAPI CD requires an open HPS window")
		}
		var initialDisc *atapicd.Disc
		var initialSHA string
		var initialBytes int
		if program.media1Req.Format == packagestore.AtapiCdFormat {
			baseImg, closer, openErr := p.store.OpenBaseImage(ctx, program.media1Req)
			if openErr != nil {
				return openErr
			}
			disc, discErr := atapicd.FromISOImage(atapicd.NewReaderAtImage(baseImg, baseImg.Size(), closer))
			if discErr != nil {
				_ = closer.Close()
				return discErr
			}
			initialDisc = disc
			initialSHA = program.media1Req.SHA256
			initialBytes = int(program.media1Req.Size)
		}
		cdSvc, cdErr := atapicd.OpenFromWindow(p.window, initialDisc)
		if cdErr != nil {
			if initialDisc != nil {
				_ = initialDisc.Close()
			}
			return cdErr
		}
		var ctrlErr error
		if initialDisc != nil {
			ctrlErr = c.AtapiCdControl(ctx, uint16(cg.FesComputerDiskControlPrepare))
			if ctrlErr == nil {
				ctrlErr = c.AtapiCdControl(ctx, uint16(cg.FesComputerDiskControlCommit))
			}
		} else {
			ctrlErr = c.AtapiCdControl(ctx, uint16(cg.FesComputerDiskControlEject))
		}
		if ctrlErr != nil {
			cdSvc.Stop()
			return ctrlErr
		}
		p.atapiCdServer = cdSvc
		p.viewMu.Lock()
		if initialDisc != nil {
			p.mediaUnits[cg.FesComputerAtapiCdUnit] = programMediaUnitState{
				mounted:    true,
				format:     packagestore.AtapiCdFormat,
				bytes:      initialBytes,
				sha256:     initialSHA,
				baseSHA256: initialSHA,
			}
		} else {
			p.mediaUnits[cg.FesComputerAtapiCdUnit] = programMediaUnitState{}
		}
		p.viewMu.Unlock()
	}

	if sample != nil {
		var held computer.FetchActivity
		if err := sample(&held); err != nil {
			return err
		}
		if held != o.Held {
			return fmt.Errorf("%w: fetches changed during held standard core setup", ErrProgramExecution)
		}
	}
	return nil
}

func loadUnitMedia(ctx context.Context, c *computer.Computer, unit uint8, format string, data []byte, deadline time.Time, live bool) error {
	switch format {
	case "":
		if live {
			return c.LoadTape(ctx, data)
		}
		return c.LoadInitialTape(ctx, data)
	case packagestore.SpectrumTapeFormat:
		if live {
			return c.LoadSpectrumTape(ctx, data, false, deadline)
		}
		return c.LoadInitialSpectrumTape(ctx, data)
	case packagestore.SpectrumFullTapeFormat, packagestore.SpectrumSnapshotFormat:
		return c.LoadSpectrumTape(ctx, data, false, deadline)
	case packagestore.SpectrumDiskFormat:
		if unit == uint8(cg.FesComputerSpectrumDiskUnit) {
			return c.LoadSpectrumDisk(ctx, data, false, deadline)
		}
		return c.InsertMedia(ctx, unit, data, cg.FesComputerSpectrumDiskMinBytes, cg.FesComputerSpectrumDiskMaxBytes, false, deadline)
	case packagestore.AtariStFloppyFormat:
		if unit == uint8(cg.FesComputerAtariStFloppyUnit) {
			return c.LoadAtariStFloppy(ctx, data, false, deadline)
		}
		return c.InsertMedia(ctx, unit, data, cg.FesComputerAtariStFloppyBytes, cg.FesComputerAtariStFloppyGeometryMaxBytes, false, deadline)
	case packagestore.PcxtFloppyFormat:
		if c.Capabilities()&cg.FesComputerCapabilityMediaPcxtFloppy != 0 && unit == uint8(cg.FesComputerPcxtFloppyUnit) {
			return c.LoadPcxtFloppy(ctx, data, false, deadline)
		}
		return c.InsertMedia(ctx, unit, data, 512, 3<<20, false, deadline)
	case packagestore.C64DiskFormat:
		if live {
			return c.InsertMedia(ctx, unit, data, cg.FesComputerC64DiskBytes, cg.FesComputerC64DiskBytes, false, deadline)
		}
		return c.LoadInitialC64Disk(ctx, data, deadline)
	default:
		return fmt.Errorf("native fabric: unsupported live media format %q", format)
	}
}

func pcFloppyWindowOffset(unit uint8) uint64 {
	return uint64(cg.FesComputerPcFloppyWindowOffset) +
		uint64(unit-protocol.PcFloppyUnitA)*uint64(cg.FesComputerPcFloppyWindowStride)
}

func freezeAndCapturePCFloppyLocked(ctx context.Context, p *programService, c *computer.Computer, unit uint8, size int) ([]byte, bool, error) {
	if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlFreeze)); err != nil {
		return nil, false, err
	}
	flags, err := c.ReadFloppyFlags(ctx, unit)
	if err != nil {
		return nil, false, err
	}
	if flags&uint16(cg.FesComputerDiskFlagDirtyMask) == 0 {
		return nil, false, nil
	}
	if p.window == nil {
		return nil, false, errors.New("native program service: PC floppy save requires an open HPS window")
	}
	winSlice, err := p.window.GrantSlice(pcFloppyWindowOffset(unit), uint64(size))
	if err != nil {
		return nil, false, err
	}
	captured := slices.Clone(winSlice)
	p.window.Barrier()
	if err := p.window.Check(); err != nil {
		return nil, false, err
	}
	return captured, true, nil
}

func capturePCFloppyLocked(ctx context.Context, p *programService, c *computer.Computer, unit uint8) ([]byte, bool, error) {
	p.viewMu.Lock()
	st := p.mediaUnits[unit]
	p.viewMu.Unlock()
	if !st.mounted || st.writeProtected {
		return nil, false, nil
	}
	data, dirty, err := freezeAndCapturePCFloppyLocked(ctx, p, c, unit, st.bytes)
	if err != nil {
		return nil, false, err
	}
	if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlSaved)); err != nil {
		return nil, false, err
	}
	return data, dirty, nil
}

func savePCFloppyLocked(ctx context.Context, p *programService, c *computer.Computer, view *ProgramServiceStatus, unit uint8, ignoreReadOnly, resumeOnSuccess bool) ([]byte, bool, error) {
	p.viewMu.Lock()
	st := p.mediaUnits[unit]
	p.viewMu.Unlock()
	if !st.mounted || st.writeProtected {
		return nil, false, nil
	}
	data, isDirty, err := freezeAndCapturePCFloppyLocked(ctx, p, c, unit, st.bytes)
	if err != nil {
		return nil, false, p.fail(err)
	}
	if !isDirty || len(data) == 0 {
		if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlSaved)); err != nil {
			return nil, false, p.fail(err)
		}
		if resumeOnSuccess {
			if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlResume)); err != nil {
				return nil, false, p.fail(err)
			}
		}
		return data, isDirty, nil
	}
	if p.store == nil {
		if rErr := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlResume)); rErr != nil {
			return nil, false, p.fail(errors.Join(block.ErrReadOnly, rErr))
		}
		if ignoreReadOnly {
			return nil, false, nil
		}
		return nil, false, block.ErrReadOnly
	}
	saveKey := p.mediaSaveKey(view.Identity, protocol.PcFloppyRecordUnit, st.baseSHA256)
	unlockStorage := p.lockSharedStorage()
	saveErr := p.store.SaveMedia(ctx, saveKey, data)
	var leaseErr error
	if saveErr != nil {
		_, leaseErr = p.store.ActiveReceipt()
	}
	unlockStorage()
	if saveErr != nil {
		if rErr := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlResume)); rErr != nil {
			return nil, false, p.fail(errors.Join(saveErr, rErr))
		}
		if errors.Is(saveErr, block.ErrReadOnly) && ignoreReadOnly {
			return nil, false, nil
		}
		if leaseErr != nil {
			return nil, false, p.fail(errors.Join(saveErr, leaseErr))
		}
		return nil, false, saveErr
	}
	if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlSaved)); err != nil {
		return nil, false, p.fail(err)
	}
	if resumeOnSuccess {
		if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlResume)); err != nil {
			return nil, false, p.fail(err)
		}
	}
	sumHex := sha256HexBytes(data)
	p.viewMu.Lock()
	p.mediaUnits[unit].bytes = len(data)
	p.mediaUnits[unit].sha256 = sumHex
	if unit == 1 {
		view.DiskSHA256, view.DiskBytes = sumHex, len(data)
	}
	p.view = *view
	p.viewMu.Unlock()
	return data, true, nil
}

func ejectPCFloppyLocked(ctx context.Context, p *programService, c *computer.Computer, view *ProgramServiceStatus, unit uint8, persist bool) error {
	p.viewMu.Lock()
	st := p.mediaUnits[unit]
	p.viewMu.Unlock()
	if st.mounted && persist {
		if _, _, err := savePCFloppyLocked(ctx, p, c, view, unit, true, false); err != nil {
			return err
		}
	}
	if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlEject)); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			return err
		}
		probeErr := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlFreeze))
		flags, flagsErr := c.ReadFloppyFlags(ctx, unit)
		if computer.IsInvalidState(probeErr) && flagsErr == nil && flags == 0 {
			p.viewMu.Lock()
			p.mediaUnits[unit] = programMediaUnitState{}
			if unit == 1 {
				view.DiskSHA256, view.DiskBytes = "", 0
			}
			p.view = *view
			p.viewMu.Unlock()
			return nil
		}
		if st.writeProtected || !persist || p.store == nil {
			if rErr := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlResume)); rErr != nil {
				return p.fail(errors.Join(err, rErr))
			}
			return p.fail(err)
		}
		return p.fail(err)
	}
	p.viewMu.Lock()
	p.mediaUnits[unit] = programMediaUnitState{}
	if unit == 1 {
		view.DiskSHA256, view.DiskBytes = "", 0
	}
	p.view = *view
	p.viewMu.Unlock()
	return nil
}

func insertPCFloppyLocked(ctx context.Context, p *programService, c *computer.Computer, unit uint8, baseSHA string, data []byte, writeProtected, lockStorage bool, deadline time.Time) error {
	if p.window == nil || c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy == 0 || !protocol.PcFloppyUnit(unit) {
		return computer.ErrArgument
	}
	pf, ok := protocol.PcFloppyFormatFor(int64(len(data)))
	if !ok || (unit == protocol.PcFloppyUnitA && !pf.DriveA) || (unit == protocol.PcFloppyUnitB && !pf.DriveB) {
		return fmt.Errorf("%w: %s", computer.ErrArgument, protocol.PcFloppySizeError(unit, int64(len(data))).Message)
	}
	if baseSHA == "" {
		baseSHA = sha256HexBytes(data)
	}
	p.viewMu.Lock()
	mounted := p.mediaUnits[unit].mounted
	view := p.view
	p.viewMu.Unlock()
	if mounted {
		if err := ejectPCFloppyLocked(ctx, p, c, &view, unit, !p.skipPersistence); err != nil {
			return err
		}
	}
	image := data
	if !writeProtected && !p.skipPersistence && p.store != nil {
		saveKey := p.mediaSaveKey(view.Identity, protocol.PcFloppyRecordUnit, baseSHA)
		unlockStorage := func() {}
		if lockStorage {
			unlockStorage = p.lockSharedStorage()
		}
		if saved, ok, loadErr := p.store.LoadSavedMedia(ctx, saveKey, int64(len(data))); loadErr == nil && ok && len(saved) == len(data) {
			image = saved
		}
		unlockStorage()
	}
	if err := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlPrepare)); err != nil {
		return err
	}
	rollback := func(orig error) error {
		_ = c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlEject))
		return orig
	}
	winSlice, err := p.window.GrantSlice(pcFloppyWindowOffset(unit), uint64(len(image)))
	if err != nil {
		return rollback(err)
	}
	copy(winSlice, image)
	p.window.Barrier()
	if err := p.window.Check(); err != nil {
		return rollback(err)
	}
	crc := crc32.ChecksumIEEE(image)
	if err := c.CommitFloppy(ctx, unit, uint32(len(image)/512), uint16(pf.Cylinders), uint16(pf.Heads), uint16(pf.Sectors), crc, writeProtected, deadline); err != nil {
		return rollback(err)
	}
	sumHex := sha256HexBytes(image)
	p.viewMu.Lock()
	p.mediaUnits[unit] = programMediaUnitState{
		mounted:        true,
		writeProtected: writeProtected,
		format:         packagestore.PcFloppyFormat,
		bytes:          len(image),
		sha256:         sumHex,
		baseSHA256:     baseSHA,
	}
	if unit == 1 {
		view.DiskSHA256, view.DiskBytes = sumHex, len(image)
	}
	p.view = view
	p.viewMu.Unlock()
	return nil
}

// SwapMedia replaces or inserts unit media on a running computer session.
func (s *ProgramService) SwapMedia(ctx context.Context, session ProgramSession, unit uint8, format string, data []byte) (result error) {
	return s.swapMedia(ctx, session, unit, format, data, false, false)
}

// SwapPCFloppy inserts or replaces a PC floppy on unit 1 (A:) or 2 (B:), forcing
// writeProtected when forceWP is true.
func (s *ProgramService) SwapPCFloppy(ctx context.Context, session ProgramSession, unit uint8, data []byte, forceWP bool) (result error) {
	return s.swapMedia(ctx, session, unit, packagestore.PcFloppyFormat, data, true, forceWP)
}

// SwapATAPICD hot-swaps a Disc into ATAPI CD-ROM unit 3 while execution runs.
func (s *ProgramService) SwapATAPICD(ctx context.Context, session ProgramSession, disc *atapicd.Disc, sha256Hex string, sizeBytes int) (result error) {
	if disc == nil {
		return computer.ErrArgument
	}
	closeDisc := true
	defer func() {
		if closeDisc {
			_ = disc.Close()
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
	c := p.computer.Computer()
	if c.Capabilities()&cg.FesComputerCapabilityMediaAtapiCd == 0 || p.atapiCdServer == nil || !p.atapiCdServer.Running() {
		return computer.ErrArgument
	}
	if p.atapiCdServer.IsLocked() {
		return atapicd.ErrTrayLocked
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := c.AtapiCdControl(bounded, uint16(cg.FesComputerDiskControlPrepare)); err != nil {
		if computer.IsInvalidState(err) {
			return err
		}
		return p.fail(err)
	}
	closeDisc = false
	if err := p.atapiCdServer.InsertDisc(disc, false); err != nil {
		if p.atapiCdServer.HasDisc() {
			_ = c.AtapiCdControl(bounded, uint16(cg.FesComputerDiskControlCommit))
		} else {
			_ = c.AtapiCdControl(bounded, uint16(cg.FesComputerDiskControlEject))
		}
		return err
	}
	if err := c.AtapiCdControl(bounded, uint16(cg.FesComputerDiskControlCommit)); err != nil {
		_ = p.atapiCdServer.EjectDisc(true)
		_ = c.AtapiCdControl(bounded, uint16(cg.FesComputerDiskControlEject))
		p.viewMu.Lock()
		p.mediaUnits[protocol.AtapiCdUnit] = programMediaUnitState{}
		p.viewMu.Unlock()
		return p.fail(err)
	}
	if sha256Hex == "" {
		sha256Hex = view.DiskSHA256
	}
	p.viewMu.Lock()
	p.mediaUnits[protocol.AtapiCdUnit] = programMediaUnitState{
		mounted:    true,
		format:     packagestore.AtapiCdFormat,
		bytes:      sizeBytes,
		sha256:     sha256Hex,
		baseSHA256: sha256Hex,
	}
	p.viewMu.Unlock()
	return nil
}

func (s *ProgramService) swapMedia(ctx context.Context, session ProgramSession, unit uint8, format string, data []byte, explicitWP, writeProtected bool) (result error) {
	if unit > 2 || len(data) == 0 {
		return computer.ErrArgument
	}
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	c := p.computer.Computer()
	isPCFloppy := c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy != 0 && protocol.PcFloppyUnit(unit)
	if !isPCFloppy && unit > 1 {
		return computer.ErrArgument
	}
	if isPCFloppy && format != packagestore.PcFloppyFormat && format != "" {
		return computer.ErrArgument
	}
	baseSHA := sha256HexBytes(data)
	payload := data
	if !isPCFloppy && format == packagestore.SpectrumSnapshotFormat {
		if p.plan == nil || p.plan.state == nil || p.plan.state.program == nil {
			return ErrProgramSession
		}
		machine, zxrs, snapErr := computer.ConvertSpectrumSNA(data)
		if snapErr != nil {
			return errors.Join(computer.ErrArgument, snapErr)
		}
		if !computer.SpectrumSnapshotMachineSupported(p.plan.state.program.descriptor, machine) {
			return fmt.Errorf("%w: snapshot machine class %d unsupported by active Spectrum core", computer.ErrArgument, machine)
		}
		payload = zxrs
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	budget := 30 * time.Second
	if calc, calcErr := standardMediaTransferBudget(format, len(payload), p.limits.Timeout); calcErr == nil && calc > budget {
		budget = calc
	}
	deadline := p.limits.Now().Add(budget)
	bounded, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if isPCFloppy {
		wp := p.skipPersistence || p.store == nil || (explicitWP && writeProtected)
		if err := insertPCFloppyLocked(bounded, p, c, unit, baseSHA, payload, wp, true, deadline); err != nil {
			if errors.Is(err, computer.ErrArgument) {
				return err
			}
			return p.fail(err)
		}
		return nil
	}
	p.viewMu.Lock()
	mounted := p.mediaUnits[unit].mounted
	p.viewMu.Unlock()
	var frozen bool
	if mounted && !p.skipPersistence {
		var saveErr error
		if _, _, frozen, saveErr = saveMountedMediaLocked(bounded, p, c, &view, unit, true, true, false); saveErr != nil {
			return saveErr
		}
	}
	if err := loadUnitMedia(bounded, c, unit, format, payload, deadline, true); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			if frozen {
				if rErr := c.ResumeMedia(bounded, unit); rErr != nil {
					return p.fail(errors.Join(err, rErr))
				}
			}
			return err
		}
		return p.fail(err)
	}
	sumHex := sha256HexBytes(payload)
	p.viewMu.Lock()
	p.mediaUnits[unit] = programMediaUnitState{
		mounted:    true,
		format:     format,
		bytes:      len(payload),
		sha256:     sumHex,
		baseSHA256: baseSHA,
	}
	if unit == 0 {
		view.TapeSHA256, view.TapeBytes = sumHex, len(payload)
	} else {
		view.DiskSHA256, view.DiskBytes = sumHex, len(payload)
	}
	p.view = view
	p.viewMu.Unlock()
	return nil
}

// EjectMedia ejects a mounted removable media unit on a running core.
func (s *ProgramService) EjectMedia(ctx context.Context, session ProgramSession, unit uint8) (result error) {
	if unit > protocol.AtapiCdUnit {
		return computer.ErrArgument
	}
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	c := p.computer.Computer()
	isPCFloppy := c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy != 0 && protocol.PcFloppyUnit(unit)
	isATAPICD := c.Capabilities()&cg.FesComputerCapabilityMediaAtapiCd != 0 && unit == protocol.AtapiCdUnit
	if !isPCFloppy && !isATAPICD && unit > 1 {
		return computer.ErrArgument
	}
	if isATAPICD && (p.atapiCdServer == nil || !p.atapiCdServer.Running()) {
		return computer.ErrArgument
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	p.viewMu.Lock()
	mounted := p.mediaUnits[unit].mounted
	p.viewMu.Unlock()
	timeout := 5 * time.Second
	if mounted && !p.skipPersistence {
		timeout = 30 * time.Second
	}
	bounded, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if isPCFloppy {
		return ejectPCFloppyLocked(bounded, p, c, &view, unit, !p.skipPersistence)
	}
	if isATAPICD {
		if err := p.atapiCdServer.EjectDisc(false); err != nil {
			return err
		}
		if err := c.AtapiCdControl(bounded, uint16(cg.FesComputerDiskControlEject)); err != nil {
			return p.fail(err)
		}
		p.viewMu.Lock()
		p.mediaUnits[protocol.AtapiCdUnit] = programMediaUnitState{}
		p.viewMu.Unlock()
		return nil
	}
	var frozen bool
	if mounted && !p.skipPersistence {
		var saveErr error
		if _, _, frozen, saveErr = saveMountedMediaLocked(bounded, p, c, &view, unit, true, true, false); saveErr != nil {
			return saveErr
		}
	}
	if err := c.EjectMedia(bounded, unit); err != nil {
		if errors.Is(err, computer.ErrArgument) {
			if frozen {
				if rErr := c.ResumeMedia(bounded, unit); rErr != nil {
					return p.fail(errors.Join(err, rErr))
				}
			}
			return err
		}
		return p.fail(err)
	}
	p.viewMu.Lock()
	p.mediaUnits[unit] = programMediaUnitState{}
	if unit == 0 {
		view.TapeSHA256, view.TapeBytes = "", 0
	} else {
		view.DiskSHA256, view.DiskBytes = "", 0
	}
	p.view = view
	p.viewMu.Unlock()
	return nil
}

// SaveMedia captures dirty writable media for unit (if modified) and persists
// it to packagestore when storage is active and writable.
func (s *ProgramService) SaveMedia(ctx context.Context, session ProgramSession, unit uint8) (saved []byte, dirty bool, result error) {
	if unit > 2 {
		return nil, false, computer.ErrArgument
	}
	p, view, err := s.begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return nil, false, ErrProgramSession
	}
	c := p.computer.Computer()
	isPCFloppy := c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy != 0 && protocol.PcFloppyUnit(unit)
	if !isPCFloppy && unit > 1 {
		return nil, false, computer.ErrArgument
	}
	if p.skipPersistence {
		return nil, false, block.ErrReadOnly
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return nil, false, err
	}
	defer p.finishNetwork(&result)
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if isPCFloppy {
		return savePCFloppyLocked(bounded, p, c, &view, unit, false, true)
	}
	saved, dirty, _, err = saveMountedMediaLocked(bounded, p, c, &view, unit, false, false, true)
	return saved, dirty, err
}

func saveMountedMediaLocked(
	bounded context.Context,
	p *programService,
	c *computer.Computer,
	view *ProgramServiceStatus,
	unit uint8,
	ignoreUnsupported bool,
	ignoreReadOnly bool,
	resumeOnSuccess bool,
) ([]byte, bool, bool, error) {
	var data []byte
	var isDirty, frozen bool
	var err error
	if resumeOnSuccess {
		data, isDirty, err = c.CaptureWritableMedia(bounded, unit)
		frozen = isDirty && len(data) > 0
	} else {
		data, isDirty, frozen, err = c.CaptureWritableMediaFrozen(bounded, unit)
	}
	if err != nil {
		if errors.Is(err, computer.ErrArgument) {
			if ignoreUnsupported {
				return nil, false, false, nil
			}
			return nil, false, false, err
		}
		return nil, false, false, p.fail(err)
	}
	if !isDirty || len(data) == 0 {
		if !resumeOnSuccess && frozen {
			// RTL requires saved_authorized before accepting MediaBegin/MediaEject while frozen.
			if err := c.MarkMediaSaved(bounded, unit); err != nil {
				return nil, false, false, p.fail(err)
			}
			return data, false, true, nil
		}
		return data, isDirty, false, nil
	}
	if p.store == nil {
		if rErr := c.ResumeMedia(bounded, unit); rErr != nil {
			return nil, false, false, p.fail(errors.Join(block.ErrReadOnly, rErr))
		}
		if ignoreReadOnly {
			return nil, false, false, nil
		}
		return nil, false, false, block.ErrReadOnly
	}
	p.viewMu.Lock()
	baseSHA := p.mediaUnits[unit].baseSHA256
	p.viewMu.Unlock()
	saveKey := p.mediaSaveKey(view.Identity, unit, baseSHA)
	unlockStorage := p.lockSharedStorage()
	saveErr := p.store.SaveMedia(bounded, saveKey, data)
	var leaseErr error
	if saveErr != nil {
		_, leaseErr = p.store.ActiveReceipt()
	}
	unlockStorage()
	if saveErr != nil {
		if rErr := c.ResumeMedia(bounded, unit); rErr != nil {
			return nil, false, false, p.fail(errors.Join(saveErr, rErr))
		}
		if errors.Is(saveErr, block.ErrReadOnly) && ignoreReadOnly {
			return nil, false, false, nil
		}
		if leaseErr != nil {
			return nil, false, false, p.fail(errors.Join(saveErr, leaseErr))
		}
		return nil, false, false, saveErr
	}
	if err := c.MarkMediaSaved(bounded, unit); err != nil {
		return nil, false, false, p.fail(err)
	}
	if resumeOnSuccess {
		if err := c.ResumeMedia(bounded, unit); err != nil {
			return nil, false, false, p.fail(err)
		}
	}
	sumHex := sha256HexBytes(data)
	p.viewMu.Lock()
	p.mediaUnits[unit].bytes = len(data)
	p.mediaUnits[unit].sha256 = sumHex
	if unit == 0 {
		view.TapeSHA256, view.TapeBytes = sumHex, len(data)
	} else {
		view.DiskSHA256, view.DiskBytes = sumHex, len(data)
	}
	p.view = *view
	p.viewMu.Unlock()
	return data, true, !resumeOnSuccess, nil
}

func (b *ProgramBackend) describeStandardMedia(v ProgramServiceStatus, wire map[string]any) {
	if b == nil || b.service == nil || v.State != ProgramRunning {
		return
	}
	units := b.service.MediaUnits()
	if len(units) > 0 {
		wire["media_units"] = units
	}
	caps := b.service.Capabilities(b.session)
	if caps != 0 {
		wire["capabilities"] = caps
	}
}

func (b *ProgramBackend) mediaRequest(r *http.Request) (*http.Response, bool, error) {
	if b == nil || b.service == nil {
		return nil, false, nil
	}
	path := r.URL.Path
	if r.Method == http.MethodGet && path == "/api/v1/health" {
		v := b.service.Status()
		targetOK := v.State != ProgramParked && v.State != ProgramRebootRequired
		health := map[string]any{
			"status":     "ok",
			"ready":      true,
			"state":      v.State,
			"owner":      v.Owner,
			"generation": v.Generation,
			"held":       v.Held,
			"target": map[string]any{
				"reachable": targetOK,
				"ready":     targetOK,
				"connection": map[string]any{
					"state": "",
				},
			},
		}
		if v.State == ProgramRunning {
			health["capabilities"] = b.service.Capabilities(b.session)
			health["media_units"] = b.service.MediaUnits()
		}
		resp, err := programResponse(r, http.StatusOK, health)
		return resp, true, err
	}
	if r.Method != http.MethodPost {
		return nil, false, nil
	}
	switch path {
	case "/api/v1/session/media/swap":
		if err := b.lockOperation(r.Context()); err != nil {
			resp, rerr := httpBusyOrLockError(r, err)
			return resp, true, rerr
		}
		defer b.operation.Unlock()
		var req struct {
			Unit           uint8  `json:"unit"`
			Format         string `json:"format"`
			DataBase64     string `json:"data_base64"`
			WriteProtected bool   `json:"write_protected,omitempty"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
			resp, rErr := programError(r, http.StatusBadRequest, "INVALID_REQUEST", "invalid swap request")
			return resp, true, rErr
		}
		raw, err := base64.StdEncoding.DecodeString(req.DataBase64)
		if err != nil {
			resp, rErr := programError(r, http.StatusBadRequest, "INVALID_REQUEST", "invalid base64 media payload")
			return resp, true, rErr
		}
		if err := b.withInputPaused(r.Context(), func() error {
			if req.WriteProtected && req.Format == packagestore.PcFloppyFormat {
				return b.service.SwapPCFloppy(r.Context(), b.session, req.Unit, raw, true)
			}
			return b.service.SwapMedia(r.Context(), b.session, req.Unit, req.Format, raw)
		}); err != nil {
			resp, rErr := programError(r, http.StatusConflict, "MEDIA_SWAP_FAILED", err.Error())
			return resp, true, rErr
		}
		b.publish()
		resp, rErr := programResponse(r, http.StatusOK, b.snapshot())
		return resp, true, rErr

	case "/api/v1/session/media/eject":
		if err := b.lockOperation(r.Context()); err != nil {
			resp, rerr := httpBusyOrLockError(r, err)
			return resp, true, rerr
		}
		defer b.operation.Unlock()
		var req struct {
			Unit uint8 `json:"unit"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			resp, rErr := programError(r, http.StatusBadRequest, "INVALID_REQUEST", "invalid eject request")
			return resp, true, rErr
		}
		if err := b.withInputPaused(r.Context(), func() error {
			return b.service.EjectMedia(r.Context(), b.session, req.Unit)
		}); err != nil {
			resp, rErr := programError(r, http.StatusConflict, "MEDIA_EJECT_FAILED", err.Error())
			return resp, true, rErr
		}
		b.publish()
		resp, rErr := programResponse(r, http.StatusOK, b.snapshot())
		return resp, true, rErr

	case "/api/v1/session/media/save":
		if err := b.lockOperation(r.Context()); err != nil {
			resp, rerr := httpBusyOrLockError(r, err)
			return resp, true, rerr
		}
		defer b.operation.Unlock()
		var req struct {
			Unit uint8 `json:"unit"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			resp, rErr := programError(r, http.StatusBadRequest, "INVALID_REQUEST", "invalid save request")
			return resp, true, rErr
		}
		var data []byte
		var dirty bool
		if err := b.withInputPaused(r.Context(), func() error {
			var sErr error
			data, dirty, sErr = b.service.SaveMedia(r.Context(), b.session, req.Unit)
			return sErr
		}); err != nil {
			resp, rErr := programError(r, http.StatusConflict, "MEDIA_SAVE_FAILED", err.Error())
			return resp, true, rErr
		}
		sumHex := ""
		if len(data) > 0 {
			sum := sha256.Sum256(data)
			sumHex = hex.EncodeToString(sum[:])
		}
		resp, rErr := programResponse(r, http.StatusOK, map[string]any{
			"unit":   req.Unit,
			"dirty":  dirty,
			"bytes":  len(data),
			"sha256": sumHex,
		})
		return resp, true, rErr
	}
	return nil, false, nil
}
