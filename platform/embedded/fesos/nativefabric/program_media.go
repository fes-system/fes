// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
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

	"github.com/fes-system/fes/platform/de25runtime/atapaged"
	"github.com/fes-system/fes/platform/de25runtime/atapicd"
	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/fabricmodel"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/de25runtime/model3loader"
	"github.com/fes-system/fes/platform/de25runtime/mpu401"
	"github.com/fes-system/fes/platform/de25runtime/pc386net"
	"github.com/fes-system/fes/platform/de25runtime/pc386serial"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type programMediaUnitState struct {
	mounted        bool
	writeProtected bool
	persistent     bool
	format         string
	recordLayout   string
	gameID         string
	revision       string
	bytes          int
	sha256         string
	baseSHA256     string
	lastImage      []byte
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
	if p.prShellActive && p.prShellRunning {
		st := p.prShellAtaState
		if !st.mounted {
			return nil
		}
		return []ProgramMediaUnit{{Unit: protocol.AtaDiskUnit, Mounted: true, Format: st.format, Bytes: st.bytes, SHA256: st.sha256}}
	}
	if p.view.State != ProgramRunning {
		return nil
	}
	// Dreamcast binds its read-only tracks at launch, outside the swappable
	// computer slots. A BIOS-only session has no bound tracks.
	if p.view.Identity.CoreID == protocol.DreamcastCore && len(p.activeTrackPaths) != 0 {
		return []ProgramMediaUnit{{Unit: 0, Mounted: true, Format: packagestore.DreamcastGDIFormat}}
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

func (p *programService) coreV2PersistSaveKey(coreID string, layout computer.DataLayout) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("fes.core|persist|v1|%s|%d|%d|%d", coreID, layout.Tag, layout.Major, layout.Minor)))
	return fmt.Sprintf("W_%s_%x", p.sanitizeSaveID(coreID), sum[:8])
}

func (p *programService) coreV2MediaSaveKey(coreID string, unit uint8, baseSHA256 string) string {
	core := p.sanitizeSaveID(coreID)
	sum := sha256.Sum256([]byte(fmt.Sprintf("fes.core|v1|%d|%s|%s", unit, coreID, baseSHA256)))
	return fmt.Sprintf("M%d_%s_%x", unit, core, sum[:8])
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
	case packagestore.C64TapeFormat:
		return computer.C64TapeTransferBudget(size, step)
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

var pongProgressLayout = computer.DataLayout{
	Tag:       1,
	Major:     1,
	Minor:     0,
	WordCount: 2,
}

func descriptorDeclaresInterface(d corepackage.Descriptor, id string) bool {
	for _, iface := range d.Interfaces {
		if iface.ID == id && iface.Major >= 1 {
			return true
		}
	}
	return false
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
		p.attachAudioPCM1(win)
		span := min(win.Config().Span, uint64(64<<10))
		if err := win.ZeroGuestMemory(0, span); err != nil {
			return err
		}
	}
	if err := p.openCoherentArenaWhileHeld(ctx, program, o.Generation); err != nil {
		return err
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
		var canonicalLayoutID string
		switch {
		case caps&cg.FesComputerCapabilityPcxtMachine != 0:
			layout = computer.PcxtMachineLayout
			defaults = computer.PcxtMachineDefaults()
			canonicalLayoutID = cg.FesComputerInterfacePcxtMachineID
		case caps&cg.FesComputerCapabilityMachineModel != 0:
			layout = computer.MachineModelLayout
			defaults = computer.MachineModelDefaults()
			canonicalLayoutID = cg.FesComputerInterfaceMachineModelID
		case caps&cg.FesComputerCapabilityPc386Machine != 0:
			layout = computer.Pc386MachineLayout
			defaults = computer.Pc386MachineDefaults()
			canonicalLayoutID = cg.FesComputerInterfacePc386MachineID
		case descriptorDeclaresInterface(program.descriptor, "fes.pong.progress"):
			layout = pongProgressLayout
			defaults = []uint16{uint16(protocol.PaddleNormal), 0}
			canonicalLayoutID = "fes.pong.progress"
		}
		if layout.WordCount > 0 {
			restore := func(words []uint16) error {
				if err := c.RestoreData(ctx, layout, words); err != nil {
					return fmt.Errorf("restore-data: %w", err)
				}
				if canonicalLayoutID == cg.FesComputerInterfaceMachineModelID {
					// DATA_COMMIT under reset is the only way to change the model.
					// Retain the accepted value after title and media overrides.
					p.viewMu.Lock()
					p.machineModel = words[cg.FesComputerMachineModelModelIndex]
					p.viewMu.Unlock()
				}
				return nil
			}
			if p.launchOptions != nil && canonicalLayoutID != "" && ((canonicalLayoutID == "fes.pong.progress" && p.launchOptions.GameID == "") || (canonicalLayoutID != "fes.pong.progress" && p.launchOptions.GameID != "")) {
				words := defaults
				rev := protocol.MediaRecordAbsent
				if canonicalLayoutID == "fes.pong.progress" {
					rec, loadErr := p.store.ReadCoreData(ctx, program.identity.CoreID)
					if loadErr != nil && !errors.Is(loadErr, packagestore.ErrState) {
						return loadErr
					}
					if loadErr == nil {
						words = []uint16{uint16(rec.PaddleSpeed), rec.BestRally}
						rev = rec.Revision
					}
				} else {
					rec, loadErr := p.store.ReadGameCoreData(ctx, program.identity.CoreID, p.launchOptions.GameID, canonicalLayoutID)
					if loadErr != nil && !errors.Is(loadErr, packagestore.ErrState) {
						return loadErr
					}
					if loadErr == nil {
						words = rec.Words
						rev = rec.Revision
					}
				}
				words = p.settings.machineWords(canonicalLayoutID, words)
				if canonicalLayoutID == cg.FesComputerInterfacePc386MachineID {
					words = p.settings.autoGameport(p.isGamepadAttached(), words)
				}
				if err := restore(words); err != nil {
					return err
				}
				p.dataLayout = layout
				p.dataSaveKey = ""
				p.dataCoreID = program.identity.CoreID
				p.dataGameID = p.launchOptions.GameID
				p.dataLayoutID = canonicalLayoutID
				p.dataRevision = rev
			} else if p.launchOptions == nil && (canonicalLayoutID == cg.FesComputerInterfacePcxtMachineID || canonicalLayoutID == cg.FesComputerInterfaceMachineModelID || canonicalLayoutID == cg.FesComputerInterfacePc386MachineID) {
				saveKey := p.machineSaveKey(program.identity)
				words := defaults
				if loaded, ok, loadErr := p.store.LoadMachineWords(ctx, saveKey, int(layout.WordCount)); loadErr == nil && ok {
					words = loaded
				} else if loadErr != nil && !errors.Is(loadErr, packagestore.ErrState) {
					return loadErr
				}
				words = p.settings.machineWords(canonicalLayoutID, words)
				if canonicalLayoutID == cg.FesComputerInterfacePc386MachineID {
					words = p.settings.autoGameport(p.isGamepadAttached(), words)
				}
				if canonicalLayoutID == cg.FesComputerInterfaceMachineModelID {
					words = p.settings.mediaModel(program, p.activeMediaPaths[0], words)
				}
				if err := restore(words); err != nil {
					return err
				}
				p.dataLayout = layout
				p.dataSaveKey = saveKey
			} else if p.settings.target.Schema.Layout == canonicalLayoutID {
				// Library uploads with only an initial floppy have a title
				// but no machine save binding. Apply picks without enabling
				// machine capture or touching any other title's record.
				words := p.settings.machineWords(canonicalLayoutID, defaults)
				if canonicalLayoutID == cg.FesComputerInterfacePc386MachineID {
					words = p.settings.autoGameport(p.isGamepadAttached(), words)
				}
				if len(p.settings.originals) != 0 {
					if err := restore(words); err != nil {
						return err
					}
				}
			}
		}
	}

	if caps&cg.FesComputerCapabilityMachineModel != 0 {
		// A first tape loads straight after a Hold, and restoring the model came
		// between. A repeated Hold keeps the restored words.
		if err := c.Hold(ctx); err != nil {
			return err
		}
	}

	ataReq := program.media1Req
	ataGameID := "ata-disk"
	ataKey := ""
	ataHeads := uint16(16)
	ataSpt := uint16(63)
	var ataCyls uint16
	var ataFlags uint16
	if p.launchOptions != nil && p.launchOptions.ATADisk != nil {
		d := p.launchOptions.ATADisk
		ataReq = packagestore.TapeRequest{
			Path:   d.Path,
			Format: packagestore.AtaDiskFormat,
			SHA256: d.SHA256,
			Size:   d.Size,
		}
		ataGameID = p.launchOptions.GameID
		ataCyls = d.Geometry.Cylinders
		ataHeads = d.Geometry.Heads
		ataSpt = d.Geometry.SectorsPerTrack
		ataFlags = uint16(d.Geometry.Translation)
		if ataGameID != "" {
			ataKey = packagestore.ATADeltaStoreKey(program.identity.CoreID, ataGameID, ataReq.SHA256)
		}
	} else if ataReq.Format == packagestore.AtaDiskFormat {
		sectors := uint32(ataReq.Size / int64(atapaged.SectorBytes))
		ataCyls = uint16(max(1, min(65535, sectors/uint32(ataHeads*ataSpt))))
		ataKey = p.mediaSaveKey(program.identity, 1, ataReq.SHA256)
	}

	if program.hasAtaPaged && ataReq.Format == packagestore.AtaDiskFormat {
		if p.window == nil {
			return errors.New("native program service: paged ATA requires an open HPS window")
		}
		isSMB := strings.HasPrefix(ataReq.Path, SMBMountPrefix+"/")
		var (
			baseImg atapaged.BaseImage
			closer  io.Closer
			err     error
		)
		if isSMB {
			baseImg, closer, err = p.store.OpenDeferredBaseImage(ctx, ataReq)
		} else {
			baseImg, closer, err = p.store.OpenBaseImage(ctx, ataReq)
		}
		if err != nil {
			return err
		}
		p.ataBaseCloser = closer
		var ds atapaged.DeltaStore
		if !isSMB && !p.skipPersistence && ataKey != "" {
			openedDS, dsErr := p.store.OpenATADeltaStore(ctx, ataKey)
			if dsErr != nil && !errors.Is(dsErr, block.ErrReadOnly) && !errors.Is(dsErr, packagestore.ErrState) {
				return dsErr
			}
			ds = openedDS
		}
		sectors := uint32(ataReq.Size / int64(atapaged.SectorBytes))
		if ds != nil {
			committed, hasCommitted, loadErr := ds.LoadCommitted(ctx)
			if loadErr != nil {
				return loadErr
			}
			if hasCommitted && (committed.BaseSHA256 != ataReq.SHA256 || committed.Sectors != sectors) {
				return fmt.Errorf("native program service: ATA delta store base mismatch (got %q/%d want %q/%d)",
					committed.BaseSHA256, committed.Sectors, ataReq.SHA256, sectors)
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
		if err := c.AtaDiskControl(ctx, uint16(cg.FesComputerDiskControlPrepare)); err != nil {
			return fmt.Errorf("prepare-ata: %w", err)
		}
		if err := c.CommitAtaDisk(ctx, sectors, ataCyls, ataHeads, ataSpt, 0, ataFlags, controlDeadline); err != nil {
			return fmt.Errorf("commit-ata: %w", err)
		}
		if ds != nil {
			if saveErr := ds.SaveCommitted(ctx, atapaged.CommittedState{
				Sectors:         sectors,
				Cylinders:       ataCyls,
				Heads:           ataHeads,
				SectorsPerTrack: ataSpt,
				BaseSHA256:      ataReq.SHA256,
			}); saveErr != nil {
				return saveErr
			}
		}
		p.viewMu.Lock()
		p.mediaUnits[cg.FesComputerAtaDiskUnit] = programMediaUnitState{
			mounted:    true,
			persistent: !p.skipPersistence && !isSMB,
			format:     packagestore.AtaDiskFormat,
			gameID:     ataGameID,
			bytes:      int(ataReq.Size),
			sha256:     ataReq.SHA256,
			baseSHA256: ataReq.SHA256,
			revision:   protocol.MediaRecordAbsent,
		}
		p.viewMu.Unlock()
	}

	var initGameID, initBaseSHA string
	if p.plan != nil && p.plan.state != nil && p.plan.state.selection != nil {
		initGameID = p.plan.state.selection.InitialGameID()
		initBaseSHA = p.plan.state.selection.InitialBaseMediaID()
	}

	loadUnit := func(unit uint8, format, baseSHA string, image []byte, limit int64, isDisk bool) error {
		if len(image) == 0 {
			return nil
		}
		if baseSHA == "" {
			baseSHA = sha256HexBytes(image)
		}
		var canonicalLayout, canonicalGame, canonicalRev string
		var canonicalPersistent bool
		isRawStTracks := format == packagestore.AtariStFloppyFormat && len(image) == int(computer.AtariStTrackImageBytes)
		if unit == 0 && !p.skipPersistence && initGameID != "" && initBaseSHA != "" &&
			(format == packagestore.AtariStFloppyFormat || format == packagestore.PcxtFloppyFormat ||
				(format == packagestore.C64DiskFormat && c.Capabilities()&cg.FesComputerCapabilityMediaC64DiskWrite != 0)) {
			canonicalLayout = packagestore.LayoutAtariStFloppy
			if format == packagestore.PcxtFloppyFormat {
				canonicalLayout = packagestore.LayoutPcxtFloppy
			} else if format == packagestore.C64DiskFormat {
				canonicalLayout = packagestore.LayoutC64Disk
			}
			canonicalGame = initGameID
			baseSHA = initBaseSHA
			canonicalPersistent = true
			if isRawStTracks {
				canonicalRev = protocol.MediaRecordAbsent
			} else {
				id := protocol.MediaRecordIdentity{
					CoreID:      program.identity.CoreID,
					GameID:      canonicalGame,
					BaseMediaID: baseSHA,
					Unit:        0,
				}
				saved, rev, present, recErr := p.store.LoadMediaRecord(ctx, id, canonicalLayout)
				if recErr != nil {
					return recErr
				}
				canonicalRev = rev
				if present {
					if len(saved) != len(image) {
						return fmt.Errorf("%w: saved disk length %d != base length %d", packagestore.ErrIncompatibleData, len(saved), len(image))
					}
					image = saved
				}
			}
		} else if !p.skipPersistence && limit > 0 && format != packagestore.C64TapeFormat && !isRawStTracks {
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
		st := programMediaUnitState{
			mounted:      true,
			persistent:   canonicalPersistent,
			format:       format,
			recordLayout: canonicalLayout,
			gameID:       canonicalGame,
			revision:     canonicalRev,
			bytes:        len(image),
			sha256:       sha256HexBytes(image),
			baseSHA256:   baseSHA,
		}
		if canonicalPersistent && !isRawStTracks {
			st.lastImage = bytes.Clone(image)
		}
		p.viewMu.Lock()
		p.mediaUnits[unit] = st
		p.viewMu.Unlock()
		return nil
	}

	if err := loadUnit(0, program.media0Format, program.media0BaseSHA, program.tape, int64(len(program.tape)), program.media0Format == packagestore.C64DiskFormat); err != nil {
		return err
	}
	if p.launchOptions != nil && len(p.launchOptions.Floppies) > 0 {
		for _, fl := range p.launchOptions.Floppies {
			wp := fl.WriteProtected || p.skipPersistence || p.store == nil
			canonical := !wp && p.launchOptions.GameID != ""
			if err := insertPCFloppyLocked(ctx, p, c, fl.Unit, fl.BaseMediaID, p.launchOptions.GameID, fl.Data, wp, canonical, false, controlDeadline); err != nil {
				return err
			}
		}
	} else if len(program.disk) != 0 && program.media1Format == packagestore.PcFloppyFormat {
		driveUnit, ok := protocol.PcFloppyDrive(int64(len(program.disk)))
		if protocol.DeclaredFloppyDisks(program.descriptor).Amiga() {
			driveUnit, ok = protocol.PcFloppyUnitA, true
		}
		if !ok {
			return fmt.Errorf("native fabric: invalid PC floppy size %d", len(program.disk))
		}
		if err := insertPCFloppyLocked(ctx, p, c, driveUnit, program.media1BaseSHA, "", program.disk, p.skipPersistence || p.store == nil, false, false, controlDeadline); err != nil {
			return err
		}
	} else if len(program.disk) != 0 && program.media1Format != packagestore.AtaDiskFormat && program.media1Format != packagestore.AtapiCdFormat {
		if err := loadUnit(1, program.media1Format, program.media1BaseSHA, program.disk, int64(len(program.disk)), program.media1Format != packagestore.C64TapeFormat); err != nil {
			return err
		}
	}
	cdReq := program.media1Req
	if p.launchOptions != nil && p.launchOptions.CD != nil {
		cdReq = packagestore.TapeRequest{
			Path:   p.launchOptions.CD.Path,
			Format: packagestore.AtapiCdFormat,
			SHA256: p.launchOptions.CD.SHA256,
			Size:   p.launchOptions.CD.Size,
		}
	}
	if caps&cg.FesComputerCapabilityMediaAtapiCd != 0 {
		if p.window == nil {
			return errors.New("native program service: ATAPI CD requires an open HPS window")
		}
		var initialDisc *atapicd.Disc
		var initialSHA string
		var initialBytes int
		if cdReq.Format == packagestore.AtapiCdFormat {
			baseImg, closer, openErr := p.store.OpenBaseImage(ctx, cdReq)
			if openErr != nil {
				return openErr
			}
			disc, discErr := atapicd.FromImage(atapicd.NewReaderAtImage(baseImg, baseImg.Size(), closer))
			if discErr != nil {
				_ = closer.Close()
				return discErr
			}
			initialDisc = disc
			initialSHA = cdReq.SHA256
			initialBytes = int(cdReq.Size)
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
	if protocol.DeclaresSaveMemory(program.descriptor) {
		// The record belongs to the game and the disc it is launched with.
		id := protocol.MediaRecordIdentity{CoreID: program.identity.CoreID}
		if p.launchOptions != nil && !p.skipPersistence && cdReq.Format == packagestore.AtapiCdFormat {
			id.GameID, id.BaseMediaID = p.launchOptions.GameID, cdReq.SHA256
		}
		memory, err := restoreSaveMemory(ctx, p.window, p.store, id)
		if err != nil {
			return err
		}
		p.saveMemory = memory
	}
	if caps&cg.FesComputerCapabilityPc386Machine != 0 {
		if p.window == nil {
			return errors.New("native program service: MPU-401 requires an open HPS window")
		}
		midiEnabled := true
		var preloadedSF *mpu401.SoundFont
		if p.launchOptions != nil && p.launchOptions.Midi != nil {
			midiEnabled = p.launchOptions.Midi.Enabled
			preloadedSF = p.launchOptions.Midi.SoundFont
			p.launchOptions.Midi.SoundFont = nil
		}
		var sink mpu401.Sink
		if midiEnabled {
			if preloadedSF != nil {
				sink = mpu401.NewSynthSink(preloadedSF)
			} else if p.store != nil {
				if sfPath, found, discErr := p.store.DiscoverDefaultSoundFont(ctx); discErr == nil && found {
					var discovered *mpu401.SoundFont
					loadErr := p.store.LoadSoundFontFile(ctx, sfPath, func(r io.Reader, size int64) error {
						var parseErr error
						discovered, parseErr = mpu401.LoadFromReader(r, size, mpu401.DefaultMaxSynthSampleBytes)
						return parseErr
					})
					if loadErr == nil && discovered != nil {
						sink = mpu401.NewSynthSink(discovered)
					}
				}
			}
		}
		mpuSvc, mpuErr := mpu401.OpenFromWindow(p.window, sink)
		if mpuErr != nil {
			return mpuErr
		}
		p.mpu401Server = mpuSvc
	}
	if p.launchOptions != nil && p.launchOptions.Net != nil && p.launchOptions.Net.Mode != "off" {
		stopMpu := func() {
			if p.mpu401Server != nil {
				p.mpu401Server.Stop()
				p.mpu401Server = nil
			}
		}
		if p.window == nil {
			stopMpu()
			return errors.New("native program service: pc386-net requires an open HPS window")
		}
		host := p.currentPC386NetHost()
		if host == nil {
			stopMpu()
			return errors.New("native program service: pc386-net requires an active host network")
		}
		netSvc, netErr := pc386net.OpenFromWindow(p.window, *p.launchOptions.Net, host)
		if netErr != nil {
			stopMpu()
			return netErr
		}
		p.pc386NetServer = netSvc
	}
	if p.launchOptions != nil && p.launchOptions.Serial != nil && p.launchOptions.Serial.Mode != "off" {
		stopPrior := func() {
			p.pc386SerialPending = nil
			if p.pc386NetServer != nil {
				p.pc386NetServer.Stop()
				p.pc386NetServer = nil
			}
			if p.mpu401Server != nil {
				p.mpu401Server.Stop()
				p.mpu401Server = nil
			}
		}
		if p.window == nil {
			stopPrior()
			return errors.New("native program service: pc386-serial requires an open HPS window")
		}
		if p.currentPC386SerialTransport() == nil {
			stopPrior()
			return errors.New("native program service: pc386-serial requires an active host network transport")
		}
		// Defer Service.Start (which synchronously calls ListenTCP for tcp_listen
		// or modem with ListenPort > 0) until launchWithRetainer resumes the link.
		cfg := *p.launchOptions.Serial
		p.pc386SerialPending = &cfg
	}
	if p.launchOptions != nil && p.launchOptions.Model3 != nil {
		if p.window == nil {
			return errors.New("native program service: Model 3 requires an open HPS window")
		}
		loader, loadErr := openModel3Loader(p.computer.port, p.kickWatchdog)
		if loadErr != nil {
			return loadErr
		}
		var saved *model3loader.Persistence
		if !p.skipPersistence && p.store != nil && p.launchOptions.GameID != "" {
			var pErr error
			saved, pErr = p.store.LoadModel3Persistence(ctx, p.launchOptions.GameID)
			if pErr != nil {
				return pErr
			}
		}
		ra, sz, closer, openErr := p.store.OpenStagedDiskImage(ctx, p.launchOptions.Model3.SHA256)
		if openErr != nil {
			return openErr
		}
		m3Start := p.limits.Now()
		m3Err := loader.LoadImage(ctx, p.launchOptions.Model3.Header, ra, sz, saved)
		_ = closer.Close()
		now := p.limits.Now()
		if !now.Before(m3Start) {
			o.DiskElapsedNS += int64(now.Sub(m3Start))
			*last = now
		}
		if m3Err != nil {
			return m3Err
		}
		p.model3Loader = loader
		p.model3Saved = saved
		p.model3GameID = p.launchOptions.GameID
	}
	if p.launchOptions != nil && p.launchOptions.NDS != nil {
		if p.window == nil {
			return errors.New("native program service: DS requires an open HPS window")
		}
		nds := p.launchOptions.NDS
		loader, loadErr := openNDSLoader(p.computer.port, p.kickWatchdog, p.wallClockNow)
		if loadErr != nil {
			return loadErr
		}
		var saved []byte
		if !p.skipPersistence && p.store != nil && p.launchOptions.GameID != "" {
			var pErr error
			saved, pErr = p.store.LoadNDSBackup(ctx, p.launchOptions.GameID, nds.CardSHA256, nds.SaveBytes)
			if pErr != nil {
				return pErr
			}
		}
		ra, sz, closer, openErr := p.store.OpenStagedDiskImage(ctx, nds.CardSHA256)
		if openErr != nil {
			return openErr
		}
		ndsStart := p.limits.Now()
		ndsErr := loader.LoadImage(ctx, ra, sz, nds.SaveBytes, nds.Firmware, nds.BIOS7, nds.BIOS9, saved)
		_ = closer.Close()
		now := p.limits.Now()
		if !now.Before(ndsStart) {
			o.DiskElapsedNS += int64(now.Sub(ndsStart))
			*last = now
		}
		if ndsErr != nil {
			return ndsErr
		}
		p.ndsLoader = loader
		p.ndsGameID = p.launchOptions.GameID
		p.ndsCardSHA256 = nds.CardSHA256
	}

	if sample != nil {
		var held computer.FetchActivity
		if err := sample(&held); err != nil {
			p.model3Loader = nil
			p.model3Saved = nil
			p.model3GameID = ""
			p.ndsLoader = nil
			p.ndsGameID = ""
			p.ndsCardSHA256 = ""
			p.pc386SerialPending = nil
			if p.pc386SerialServer != nil {
				p.pc386SerialServer.Stop()
				p.pc386SerialServer = nil
			}
			if p.pc386NetServer != nil {
				p.pc386NetServer.Stop()
				p.pc386NetServer = nil
			}
			if p.mpu401Server != nil {
				p.mpu401Server.Stop()
				p.mpu401Server = nil
			}
			return err
		}
		if held != o.Held {
			p.model3Loader = nil
			p.model3Saved = nil
			p.model3GameID = ""
			p.ndsLoader = nil
			p.ndsGameID = ""
			p.ndsCardSHA256 = ""
			p.pc386SerialPending = nil
			if p.pc386SerialServer != nil {
				p.pc386SerialServer.Stop()
				p.pc386SerialServer = nil
			}
			if p.pc386NetServer != nil {
				p.pc386NetServer.Stop()
				p.pc386NetServer = nil
			}
			if p.mpu401Server != nil {
				p.mpu401Server.Stop()
				p.mpu401Server = nil
			}
			return fmt.Errorf("%w: fetches changed during held standard core setup", ErrProgramExecution)
		}
	}
	return nil
}

type hpsWindowMemory struct {
	win *hpswindow.Window
}

func (m hpsWindowMemory) Slice(offset, length uint64) ([]byte, error) {
	return m.win.GrantSlice(offset, length)
}

func (m hpsWindowMemory) Barrier() {
	m.win.Barrier()
}

func (p *programService) startPendingPC386Serial() error {
	cfg := p.pc386SerialPending
	p.pc386SerialPending = nil
	if cfg == nil || cfg.Mode == "off" {
		return nil
	}
	if p.window == nil {
		return errors.New("native program service: pc386-serial requires an open HPS window")
	}
	transport := p.currentPC386SerialTransport()
	if transport == nil {
		return errors.New("native program service: pc386-serial requires an active host network transport")
	}
	serialSvc := pc386serial.NewService(hpsWindowMemory{win: p.window}, transport)
	if err := serialSvc.Start(*cfg); err != nil {
		return err
	}
	p.pc386SerialServer = serialSvc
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
	case packagestore.C64TapeFormat:
		if unit != protocol.C64TapeUnit || c.Capabilities()&cg.FesComputerCapabilityMediaC64Tape == 0 || !protocol.ValidC64Tape(data) {
			return computer.ErrArgument
		}
		return c.InsertMedia(ctx, unit, data, cg.FesComputerC64TapeMinBytes, cg.FesComputerC64TapeMaxBytes, !live, deadline)
	case packagestore.C64DiskFormat:
		if unit != protocol.C64DiskUnit || c.Capabilities()&cg.FesComputerCapabilityMediaC64Disk == 0 {
			return computer.ErrArgument
		}
		if live {
			return c.InsertMedia(ctx, unit, data, cg.FesComputerC64DiskBytes, cg.FesComputerC64DiskBytes, false, deadline)
		}
		return c.LoadInitialC64Disk(ctx, data, deadline)
	default:
		return fmt.Errorf("native fabric: unsupported live media format %q", format)
	}
}

// floppyDisks returns the disks that the machine's floppy drives take.
func (p *programService) floppyDisks() protocol.FloppyDisks {
	if p.plan == nil || p.plan.state == nil || p.plan.state.program == nil {
		return protocol.PcDisks
	}
	return protocol.DeclaredFloppyDisks(p.plan.state.program.descriptor)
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
	if st.persistent && st.gameID != "" {
		id := protocol.MediaRecordIdentity{
			CoreID:      view.Identity.CoreID,
			GameID:      st.gameID,
			BaseMediaID: st.baseSHA256,
			Unit:        protocol.PcFloppyRecordUnit,
		}
		unlockStorage := p.lockSharedStorage()
		newRev, err := p.store.SaveMediaRecord(ctx, id, packagestore.LayoutPc386Floppy, st.revision, data)
		var leaseErr error
		if err != nil {
			_, leaseErr = p.store.ActiveReceipt()
		}
		unlockStorage()
		if err != nil {
			if rErr := c.FloppyControl(ctx, unit, uint16(cg.FesComputerDiskControlResume)); rErr != nil {
				return nil, false, p.fail(errors.Join(err, rErr))
			}
			if errors.Is(err, block.ErrReadOnly) && ignoreReadOnly {
				return nil, false, nil
			}
			if leaseErr != nil {
				return nil, false, p.fail(errors.Join(err, leaseErr))
			}
			return nil, false, err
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
		p.mediaUnits[unit].revision = newRev
		p.mediaUnits[unit].bytes = len(data)
		p.mediaUnits[unit].sha256 = sumHex
		if unit == 1 {
			view.DiskSHA256, view.DiskBytes = sumHex, len(data)
		}
		p.view = *view
		p.viewMu.Unlock()
		return data, true, nil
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

func insertPCFloppyLocked(ctx context.Context, p *programService, c *computer.Computer, unit uint8, baseSHA, gameID string, data []byte, writeProtected, canonical, lockStorage bool, deadline time.Time) error {
	if p.window == nil || c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy == 0 || !protocol.PcFloppyUnit(unit) {
		return computer.ErrArgument
	}
	disks := p.floppyDisks()
	if !protocol.PcFloppyDriveReads(unit, int64(len(data)), disks) {
		return fmt.Errorf("%w: %s", computer.ErrArgument, protocol.PcFloppySizeError(unit, int64(len(data)), disks).Message)
	}
	pf, _ := protocol.PcFloppyFormatFor(int64(len(data)))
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
	rev := protocol.MediaRecordAbsent
	if !writeProtected && !p.skipPersistence && p.store != nil {
		unlockStorage := func() {}
		if lockStorage {
			unlockStorage = p.lockSharedStorage()
		}
		if canonical && gameID != "" {
			id := protocol.MediaRecordIdentity{
				CoreID:      view.Identity.CoreID,
				GameID:      gameID,
				BaseMediaID: baseSHA,
				Unit:        protocol.PcFloppyRecordUnit,
			}
			saved, loadedRev, present, loadErr := p.store.LoadMediaRecord(ctx, id, packagestore.LayoutPc386Floppy)
			unlockStorage()
			if loadErr != nil {
				return loadErr
			}
			rev = loadedRev
			if present {
				if len(saved) != len(data) {
					return fmt.Errorf("%w: saved PC floppy length %d != %d", packagestore.ErrIncompatibleData, len(saved), len(data))
				}
				image = saved
			}
		} else {
			saveKey := p.mediaSaveKey(view.Identity, protocol.PcFloppyRecordUnit, baseSHA)
			if saved, ok, loadErr := p.store.LoadSavedMedia(ctx, saveKey, int64(len(data))); loadErr == nil && ok && len(saved) == len(data) {
				image = saved
			}
			unlockStorage()
		}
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
	st := programMediaUnitState{
		mounted:        true,
		writeProtected: writeProtected,
		persistent:     canonical && !writeProtected,
		format:         packagestore.PcFloppyFormat,
		bytes:          len(image),
		sha256:         sumHex,
		baseSHA256:     baseSHA,
	}
	if canonical && !writeProtected {
		st.recordLayout = packagestore.LayoutPc386Floppy
		st.gameID = gameID
		st.revision = rev
	}
	p.mediaUnits[unit] = st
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
	if c == nil || c.Capabilities()&cg.FesComputerCapabilityMediaAtapiCd == 0 || p.atapiCdServer == nil || !p.atapiCdServer.Running() {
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

// SwapLibraryMedia replaces or inserts bound durable unit media on a running computer session.
func (s *ProgramService) SwapLibraryMedia(ctx context.Context, session ProgramSession, b protocol.LibraryMediaBinding, data []byte) error {
	return s.swapMedia(ctx, session, b.Unit, "", data, protocol.PcFloppyUnit(b.Unit), b.WriteProtected, &b)
}

func (s *ProgramService) swapMedia(ctx context.Context, session ProgramSession, unit uint8, format string, data []byte, explicitWP, writeProtected bool, lib ...*protocol.LibraryMediaBinding) (result error) {
	if unit >= uint8(cg.FesCoreMediaUnitCount) || len(data) == 0 {
		return computer.ErrArgument
	}
	var libBinding *protocol.LibraryMediaBinding
	if len(lib) > 0 {
		libBinding = lib[0]
	}
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if !p.session(view, session) {
		return ErrProgramSession
	}
	if v2 := p.computer.CoreV2(); v2 != nil {
		if unit == 0 && p.hasAppCoreMediaSession() {
			p.setAppCoreUnit0Media(data)
			sumHex := sha256HexBytes(data)
			p.viewMu.Lock()
			p.mediaUnits[unit] = programMediaUnitState{
				mounted:    true,
				format:     format,
				bytes:      len(data),
				sha256:     sumHex,
				baseSHA256: sumHex,
			}
			view.setMediaDigest(unit, format, sumHex, len(data))
			view.TapeSHA256, view.TapeBytes = sumHex, len(data)
			p.view = view
			p.viewMu.Unlock()
			return nil
		}
		if scoped, _ := p.computer.port.scopedState(); scoped && p.computer.port.coreV2MediaBatch == nil {
			if err := p.pauseNetwork(ctx); err != nil {
				return err
			}
			defer p.finishNetwork(&result)
		}
		p.viewMu.Lock()
		mounted := p.mediaUnits[unit].mounted
		p.viewMu.Unlock()
		var frozen bool
		if mounted && !p.skipPersistence && v2.Capabilities()&cg.FesCoreCapabilityStorageRemovable != 0 {
			var saveErr error
			if _, _, frozen, saveErr = saveMountedMediaLocked(ctx, p, v2, &view, unit, true, true, false); saveErr != nil {
				return saveErr
			}
		}
		baseSHA := sha256HexBytes(data)
		payload := data
		if !p.skipPersistence && p.store != nil && v2.Capabilities()&cg.FesCoreCapabilityStorageRemovable != 0 {
			if info, infoErr := v2.MediaInfo(ctx, unit); infoErr == nil && uint32(info.Flags)&cg.FesCoreMediaFlagWritableMask != 0 {
				saveKey := p.coreV2MediaSaveKey(view.Identity.CoreID, unit, baseSHA)
				saved, found, loadErr := p.store.LoadSavedMedia(ctx, saveKey, packagestore.MaxSavedMediaBytes)
				if loadErr != nil && !errors.Is(loadErr, packagestore.ErrState) {
					if frozen {
						_ = v2.ResumeMedia(ctx, unit)
					}
					return loadErr
				}
				if found {
					payload = saved
				}
			}
		}
		if err := v2.InsertMedia(ctx, unit, payload, time.Time{}); err != nil {
			if errors.Is(err, computer.ErrArgument) || computer.IsInvalidState(err) {
				if frozen {
					if rErr := v2.ResumeMedia(ctx, unit); rErr != nil {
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
		} else if unit == 1 {
			view.DiskSHA256, view.DiskBytes = sumHex, len(payload)
		}
		p.view = view
		p.viewMu.Unlock()
		return nil
	}
	if unit > 2 {
		return computer.ErrArgument
	}
	c := p.computer.Computer()
	if c == nil {
		return computer.ErrArgument
	}
	isPCFloppy := c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy != 0 && protocol.PcFloppyUnit(unit)
	if !isPCFloppy && unit > 1 {
		return computer.ErrArgument
	}
	if format == "" && libBinding != nil {
		if isPCFloppy {
			format = packagestore.PcFloppyFormat
		} else if c.Capabilities()&cg.FesComputerCapabilityMediaC64Disk != 0 {
			format = packagestore.C64DiskFormat
		} else if c.Capabilities()&cg.FesComputerCapabilityMediaPcxtFloppy != 0 {
			format = packagestore.PcxtFloppyFormat
		} else {
			format = packagestore.AtariStFloppyFormat
		}
	}
	// Validate the unit, format and immutable source before freezing the old disk.
	if c.Capabilities()&cg.FesComputerCapabilityMediaC64Disk != 0 {
		switch unit {
		case protocol.C64DiskUnit:
			if format != packagestore.C64DiskFormat || int64(len(data)) != protocol.C64DiskBytes ||
				(libBinding != nil && (c.Capabilities()&cg.FesComputerCapabilityMediaC64DiskWrite == 0 ||
					libBinding.BaseMediaID != sha256HexBytes(data))) {
				return computer.ErrArgument
			}
		case protocol.C64TapeUnit:
			if libBinding != nil || c.Capabilities()&cg.FesComputerCapabilityMediaC64Tape == 0 ||
				format != packagestore.C64TapeFormat || !protocol.ValidC64Tape(data) {
				return computer.ErrArgument
			}
		}
	}
	if isPCFloppy && format != packagestore.PcFloppyFormat && format != "" {
		return computer.ErrArgument
	}
	if libBinding != nil && p.skipPersistence {
		return block.ErrReadOnly
	}
	if libBinding != nil && isPCFloppy && !writeProtected {
		otherUnit := protocol.PcFloppyUnitB
		if unit == protocol.PcFloppyUnitB {
			otherUnit = protocol.PcFloppyUnitA
		}
		p.viewMu.Lock()
		other := p.mediaUnits[otherUnit]
		p.viewMu.Unlock()
		if other.mounted && other.persistent && !other.writeProtected &&
			other.gameID == libBinding.GameID && other.baseSHA256 == libBinding.BaseMediaID {
			return fmt.Errorf("%w: disk is already writable in %s", packagestore.ErrIncompatibleData, protocol.PcFloppyDriveName(otherUnit, p.floppyDisks()))
		}
	}
	baseSHA := sha256HexBytes(data)
	if libBinding != nil {
		baseSHA = libBinding.BaseMediaID
	}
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
	paused, err := p.prepareMediaNetwork(ctx, !isPCFloppy && format != "")
	if err != nil {
		return err
	}
	if paused {
		defer p.finishNetwork(&result)
	}
	budget := 30 * time.Second
	if calc, calcErr := standardMediaTransferBudget(format, len(payload), p.limits.Timeout); calcErr == nil && calc > budget {
		budget = calc
	}
	deadline := p.limits.Now().Add(budget)
	bounded, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if isPCFloppy {
		wp := p.skipPersistence || p.store == nil || (explicitWP && writeProtected)
		gameID := ""
		canonical := false
		if libBinding != nil {
			gameID = libBinding.GameID
			canonical = !wp
		}
		return insertPCFloppyLocked(bounded, p, c, unit, baseSHA, gameID, payload, wp, canonical, true, deadline)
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
	var canonicalLayout, canonicalGame, canonicalRev string
	canonicalPersistent := false
	isRawStTracks := format == packagestore.AtariStFloppyFormat && len(payload) == int(computer.AtariStTrackImageBytes)
	if libBinding != nil {
		if !p.skipPersistence && p.store != nil {
			canonicalLayout = packagestore.LayoutAtariStFloppy
			if format == packagestore.PcxtFloppyFormat {
				canonicalLayout = packagestore.LayoutPcxtFloppy
			} else if format == packagestore.C64DiskFormat {
				canonicalLayout = packagestore.LayoutC64Disk
			}
			canonicalGame = libBinding.GameID
			canonicalPersistent = true
			if isRawStTracks {
				canonicalRev = protocol.MediaRecordAbsent
			} else {
				id := protocol.MediaRecordIdentity{
					CoreID:      view.Identity.CoreID,
					GameID:      canonicalGame,
					BaseMediaID: baseSHA,
					Unit:        0,
				}
				unlockStorage := p.lockSharedStorage()
				saved, rev, present, recErr := p.store.LoadMediaRecord(bounded, id, canonicalLayout)
				unlockStorage()
				if recErr != nil {
					if frozen {
						_ = c.ResumeMedia(bounded, unit)
					}
					return recErr
				}
				canonicalRev = rev
				if present {
					if len(saved) != len(payload) {
						if frozen {
							_ = c.ResumeMedia(bounded, unit)
						}
						return fmt.Errorf("%w: saved disk length %d != %d", packagestore.ErrIncompatibleData, len(saved), len(payload))
					}
					payload = saved
				}
			}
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
	st := programMediaUnitState{
		mounted:      true,
		persistent:   canonicalPersistent,
		format:       format,
		recordLayout: canonicalLayout,
		gameID:       canonicalGame,
		revision:     canonicalRev,
		bytes:        len(payload),
		sha256:       sumHex,
		baseSHA256:   baseSHA,
	}
	if canonicalPersistent && !isRawStTracks {
		st.lastImage = bytes.Clone(payload)
	}
	p.viewMu.Lock()
	p.mediaUnits[unit] = st
	view.setMediaDigest(unit, format, sumHex, len(payload))
	p.view = view
	p.viewMu.Unlock()
	return nil
}

// EjectMedia ejects a mounted removable media unit on a running core.
func (s *ProgramService) EjectMedia(ctx context.Context, session ProgramSession, unit uint8) (result error) {
	if unit >= uint8(cg.FesCoreMediaUnitCount) {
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
	if v2 := p.computer.CoreV2(); v2 != nil {
		if unit == 0 && p.hasAppCoreMediaSession() {
			p.setAppCoreUnit0Media(nil)
			p.viewMu.Lock()
			prevFormat := p.mediaUnits[unit].format
			prevMounted := p.mediaUnits[unit].mounted
			if prevMounted {
				view.setMediaDigest(unit, prevFormat, "", 0)
			}
			p.mediaUnits[unit] = programMediaUnitState{}
			view.TapeSHA256, view.TapeBytes = "", 0
			p.view = view
			p.viewMu.Unlock()
			return nil
		}
		p.viewMu.Lock()
		mounted := p.mediaUnits[unit].mounted
		p.viewMu.Unlock()
		var frozen bool
		if mounted && !p.skipPersistence && v2.Capabilities()&cg.FesCoreCapabilityStorageRemovable != 0 {
			var saveErr error
			if _, _, frozen, saveErr = saveMountedMediaLocked(ctx, p, v2, &view, unit, true, true, false); saveErr != nil {
				return saveErr
			}
		}
		if err := v2.EjectMedia(ctx, unit); err != nil {
			if errors.Is(err, computer.ErrArgument) || computer.IsInvalidState(err) {
				if frozen {
					if rErr := v2.ResumeMedia(ctx, unit); rErr != nil {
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
		} else if unit == 1 {
			view.DiskSHA256, view.DiskBytes = "", 0
		}
		p.view = view
		p.viewMu.Unlock()
		return nil
	}
	if unit > protocol.AtapiCdUnit {
		return computer.ErrArgument
	}
	c := p.computer.Computer()
	if c == nil {
		return computer.ErrArgument
	}
	isPCFloppy := c.Capabilities()&cg.FesComputerCapabilityMediaPcFloppy != 0 && protocol.PcFloppyUnit(unit)
	isATAPICD := c.Capabilities()&cg.FesComputerCapabilityMediaAtapiCd != 0 && unit == protocol.AtapiCdUnit
	if !isPCFloppy && !isATAPICD && unit > 1 {
		return computer.ErrArgument
	}
	if isATAPICD && (p.atapiCdServer == nil || !p.atapiCdServer.Running()) {
		return computer.ErrArgument
	}
	paused, err := p.prepareMediaNetwork(ctx, !isPCFloppy && !isATAPICD)
	if err != nil {
		return err
	}
	if paused {
		defer p.finishNetwork(&result)
	}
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
	if mounted {
		view.setMediaDigest(unit, p.mediaUnits[unit].format, "", 0)
	}
	p.mediaUnits[unit] = programMediaUnitState{}
	p.view = view
	p.viewMu.Unlock()
	return nil
}

// prepareMediaNetwork keeps the scoped C64/standard MAC live when the active
// fes.computer core exposes a guarded live-media batch aperture and the media
// path uses whitelisted live mailbox operations; otherwise it pauses the
// network and fails closed if a scoped MAC grant was lost or retired.
func (p *programService) prepareMediaNetwork(ctx context.Context, canRunLive bool) (paused bool, err error) {
	if p.network == nil {
		return false, nil
	}
	scoped, retired := false, false
	if p.computer != nil {
		scoped, retired = p.computer.port.scopedState()
	}
	if scoped && retired {
		return false, p.networkFailure(errors.New("native C64: retained uncertain MAC/control scope"))
	}
	if scoped && canRunLive && p.computer.port.liveMediaBatch != nil {
		return false, nil
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// SaveMedia captures dirty writable media for unit (if modified) and persists
// it to packagestore when storage is active and writable.
func (s *ProgramService) SaveMedia(ctx context.Context, session ProgramSession, unit uint8) (saved []byte, dirty bool, result error) {
	if unit >= uint8(cg.FesCoreMediaUnitCount) {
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
	if v2 := p.computer.CoreV2(); v2 != nil {
		if p.skipPersistence {
			return nil, false, block.ErrReadOnly
		}
		if err := p.pauseNetwork(ctx); err != nil {
			return nil, false, err
		}
		defer p.finishNetwork(&result)
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		saved, dirty, _, err = saveMountedMediaLocked(bounded, p, v2, &view, unit, false, false, true)
		return saved, dirty, err
	}
	if unit > 2 {
		return nil, false, computer.ErrArgument
	}
	c := p.computer.Computer()
	if c == nil {
		return nil, false, computer.ErrArgument
	}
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

type writableMediaEndpoint interface {
	CaptureWritableMedia(ctx context.Context, unit uint8) ([]byte, bool, error)
	CaptureWritableMediaFrozen(ctx context.Context, unit uint8) ([]byte, bool, bool, error)
	MarkMediaSaved(ctx context.Context, unit uint8) error
	ResumeMedia(ctx context.Context, unit uint8) error
}

// C64 maps the drive to unit 0 and the Datassette to unit 1. Keep the
// public disk and tape fields tied to the device through save and eject.
func (v *ProgramServiceStatus) setMediaDigest(unit uint8, format, digest string, size int) {
	if format == packagestore.C64TapeFormat || (unit == 0 && format != packagestore.C64DiskFormat) {
		v.TapeSHA256, v.TapeBytes = digest, size
	} else {
		v.DiskSHA256, v.DiskBytes = digest, size
	}
}

func saveMountedMediaLocked(
	bounded context.Context,
	p *programService,
	c writableMediaEndpoint,
	view *ProgramServiceStatus,
	unit uint8,
	ignoreUnsupported bool,
	ignoreReadOnly bool,
	resumeOnSuccess bool,
) ([]byte, bool, bool, error) {
	p.viewMu.Lock()
	unitState := p.mediaUnits[unit]
	p.viewMu.Unlock()
	// Nothing writes to an ST raw-track image, so never read it back or save it.
	if unitState.format == packagestore.AtariStFloppyFormat && unitState.bytes == int(computer.AtariStTrackImageBytes) {
		return nil, false, false, nil
	}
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
	needsCanonicalInitialPublish := (!isDirty || len(data) == 0) &&
		unitState.persistent && unitState.gameID != "" &&
		unitState.revision == protocol.MediaRecordAbsent && len(unitState.lastImage) > 0
	if (!isDirty || len(data) == 0) && !needsCanonicalInitialPublish {
		if !resumeOnSuccess && frozen {
			// RTL requires saved_authorized before accepting MediaBegin/MediaEject while frozen.
			if err := c.MarkMediaSaved(bounded, unit); err != nil {
				return nil, false, false, p.fail(err)
			}
			return data, false, true, nil
		}
		return data, isDirty, false, nil
	}
	if needsCanonicalInitialPublish {
		data = unitState.lastImage
	}
	if p.store == nil {
		if frozen {
			if rErr := c.ResumeMedia(bounded, unit); rErr != nil {
				return nil, false, false, p.fail(errors.Join(block.ErrReadOnly, rErr))
			}
		}
		if ignoreReadOnly {
			return nil, false, false, nil
		}
		return nil, false, false, block.ErrReadOnly
	}
	var saveErr error
	var leaseErr error
	if unitState.persistent && unitState.gameID != "" {
		recordUnit := uint8(0)
		id := protocol.MediaRecordIdentity{
			CoreID:      view.Identity.CoreID,
			GameID:      unitState.gameID,
			BaseMediaID: unitState.baseSHA256,
			Unit:        recordUnit,
		}
		unlockStorage := p.lockSharedStorage()
		newRev, sErr := p.store.SaveMediaRecord(bounded, id, unitState.recordLayout, unitState.revision, data)
		if sErr != nil {
			_, leaseErr = p.store.ActiveReceipt()
		}
		unlockStorage()
		saveErr = sErr
		if saveErr == nil {
			p.viewMu.Lock()
			p.mediaUnits[unit].revision = newRev
			p.mediaUnits[unit].lastImage = bytes.Clone(data)
			p.viewMu.Unlock()
		}
	} else {
		saveKey := p.mediaSaveKey(view.Identity, unit, unitState.baseSHA256)
		if _, isCoreV2 := c.(*computer.CoreV2); isCoreV2 {
			saveKey = p.coreV2MediaSaveKey(view.Identity.CoreID, unit, unitState.baseSHA256)
		}
		unlockStorage := p.lockSharedStorage()
		saveErr = p.store.SaveMedia(bounded, saveKey, data)
		if saveErr != nil {
			_, leaseErr = p.store.ActiveReceipt()
		}
		unlockStorage()
	}
	if saveErr != nil {
		if frozen {
			if rErr := c.ResumeMedia(bounded, unit); rErr != nil {
				return nil, false, false, p.fail(errors.Join(saveErr, rErr))
			}
		}
		if errors.Is(saveErr, block.ErrReadOnly) && ignoreReadOnly {
			return nil, false, false, nil
		}
		if leaseErr != nil {
			return nil, false, false, p.fail(errors.Join(saveErr, leaseErr))
		}
		return nil, false, false, saveErr
	}
	if frozen {
		if err := c.MarkMediaSaved(bounded, unit); err != nil {
			return nil, false, false, p.fail(err)
		}
		if resumeOnSuccess {
			if err := c.ResumeMedia(bounded, unit); err != nil {
				return nil, false, false, p.fail(err)
			}
		}
	}
	sumHex := sha256HexBytes(data)
	p.viewMu.Lock()
	p.mediaUnits[unit].bytes = len(data)
	p.mediaUnits[unit].sha256 = sumHex
	view.setMediaDigest(unit, p.mediaUnits[unit].format, sumHex, len(data))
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
