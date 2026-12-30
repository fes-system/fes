package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/meshcontent"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func (s *Service) launchCoreEntry(parent context.Context, gameID string, snap launchSnapshot) (result protocol.CachedLaunchResponse, resultErr error) {
	budget := s.uploadTimeout
	if snap.directCD != nil {
		budget = max(budget, 5*time.Minute)
	}
	ctx, cancel := serviceTimeout(parent, budget)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return protocol.CachedLaunchResponse{}, corePackageRequestFailure(err)
	}
	defer release()
	if err := s.revalidateLaunchSnapshot(snap); err != nil {
		if errors.Is(err, ErrLaunchSnapshot) || errors.Is(err, meshcontent.ErrUnboundNode) {
			return protocol.CachedLaunchResponse{}, err
		}
		return protocol.CachedLaunchResponse{}, corePackageRequestFailure(err)
	}
	defer s.clearUnstartedSessionTarget()
	// The last play DisplaySink changes only when the whole launch
	// succeeded. A firmware or media failure stops the core and leaves
	// the remembered sink in place. This runs after the media cleanup
	// below has joined its errors.
	defer func() {
		if resultErr == nil {
			s.notePlayDisplaySink()
		}
	}()
	var entry catalog.CoreEntry
	var launchMedia []*coreEntryMedia
	var hardDisk *hardDiskSource
	var floppies []*floppySource
	var cd *cdSource
	var onFolderDisc bool
	cancelAfterDisc := func() {}
	defer func() { cancelAfterDisc() }()
	var gd *catalog.PceCDImage
	var m3, nds *catalog.PceCDImage
	var imageSHA string
	// readDisks opens every filled slot's disk and binds it to the game. The
	// disks stay open for staging until the launch returns.
	readDisks := func(ctx context.Context, descriptor corepackage.Descriptor) (*protocol.LibraryMachineBinding, time.Duration, error) {
		machine := &protocol.LibraryMachineBinding{GameID: entry.GameID}
		budget := hardDiskActivationBudget
		if cd != nil { // the disc of a games folder
			machine.CD, budget = &cd.cd, max(budget, CdImportBudget(cd.cd.Size))
		}
		for _, slot := range entry.Media {
			switch {
			case slot.Unit == protocol.AtaDiskUnit && slot.Role == protocol.HardDiskRole && protocol.DeclaresAtaDisk(descriptor):
				source, err := s.readHardDisk(ctx, slot, entry.DiskGeometry, protocol.AtaDiskMaxBytesFor(descriptor))
				if err != nil {
					return nil, 0, err
				}
				hardDisk, machine.Disk = source, &source.disk
				budget = max(budget, HardDiskImportBudget(source.disk.Size))
			case protocol.PcFloppyUnit(slot.Unit) && slot.Role == protocol.FloppyRole && protocol.DeclaresPcFloppy(descriptor):
				source, err := s.readLaunchFloppy(ctx, slot, protocol.DeclaresPcFloppyAdf(descriptor))
				if err != nil {
					return nil, 0, err
				}
				floppies = append(floppies, source)
				machine.Floppies = append(machine.Floppies, source.floppy)
			case slot.Unit == protocol.AtapiCdUnit && slot.Role == protocol.CDRole && protocol.DeclaresAtapiCd(descriptor):
				source, err := s.readLaunchCD(ctx, slot)
				if err != nil {
					return nil, 0, err
				}
				cd, machine.CD = source, &source.cd
				budget = max(budget, CdImportBudget(source.cd.Size))
			default:
				return nil, 0, protocol.HardDiskRequestError()
			}
		}
		return machine, budget, nil
	}
	defer func() {
		resultErr = errors.Join(resultErr, hardDisk.Close(), cd.Close(), closeCoreEntryMediaList(launchMedia))
		if gd != nil {
			resultErr = errors.Join(resultErr, gd.Close())
		}
		if nds != nil {
			resultErr = errors.Join(resultErr, nds.Close())
		}
		if m3 != nil {
			resultErr = errors.Join(resultErr, m3.Close())
		}
		for _, f := range floppies {
			resultErr = errors.Join(resultErr, f.Close())
		}
	}()
	status, err := s.loadCoreLocked(ctx, parent, func(ctx context.Context) (coreLoadSource, error) {
		if snap.directCD != nil {
			var err error
			entry, err = s.boundDiscEntry(ctx, snap.directCD)
			if err != nil {
				return coreLoadSource{}, err
			}
		} else {
			selected, err := s.CoreEntry(ctx, gameID)
			if err != nil {
				return coreLoadSource{}, err
			}
			entry = selected
		}
		inspection, data, err := s.readInstalledCore(ctx, entry.PackageID)
		if err != nil {
			return coreLoadSource{}, err
		}
		if inspection.Descriptor.Core.ID != entry.CoreID {
			return coreLoadSource{}, canonicalError(protocol.CodeInvalidArchive, nil)
		}
		if err := libraryVideoAdmission(inspection); err != nil {
			return coreLoadSource{}, err
		}
		if err := validateROMMediaContract(inspection.Descriptor); err != nil {
			return coreLoadSource{}, err
		}
		if (protocol.DeclaresLaunchDisks(inspection.Descriptor) || protocol.DeclaresPc386Machine(inspection.Descriptor)) &&
			(inspection.Descriptor.ROM != nil || inspection.Descriptor.Format == 4) &&
			(protocol.DeclaresPc386Machine(inspection.Descriptor) || !corepackage.FirmwareUpload(inspection.Descriptor)) {
			// Only an uploaded ROM travels with the game's disks; a ROM-linked
			// launch would send neither the game nor its disks.
			return coreLoadSource{}, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission",
				Message: "a package with a hard disk, a CD drive or a pc386 machine record cannot link a ROM"}
		}
		if protocol.StartsFromCD(inspection.Descriptor) {
			if cd, err = s.folderDisc(parent, entry); err != nil {
				return coreLoadSource{}, err
			}
			if onFolderDisc = cd != nil; onFolderDisc {
				// A copy may have used up the launch's time.
				ctx, cancelAfterDisc = serviceTimeout(parent, s.uploadTimeout)
			}
		}
		if protocol.RequiresCoreMedia(inspection.Descriptor) && !onFolderDisc && !(inspection.Descriptor.ROM != nil && inspection.Descriptor.ROM.Role == "cartridge") && !entry.HasMedia() && snap.directCD == nil {
			return coreLoadSource{}, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission",
				Message: "application requires selected library media before launch"}
		}
		if protocol.DeclaresNDS(inspection.Descriptor) || (snap.directCD != nil && snap.directCD.ndsCard != nil) {
			if snap.directCD == nil || snap.directCD.ndsCard == nil || entry.HasMedia() ||
				inspection.PackageID != entry.PackageID || !protocol.DeclaresNDS(inspection.Descriptor) {
				return coreLoadSource{}, directCDPackageError("select a DS card and its backup capacity")
			}
			nds, err = s.readNDSCard(ctx, entry.GameID, snap.directCD.ndsCard.SHA256)
			if err != nil {
				return coreLoadSource{}, err
			}
			card := *snap.directCD.ndsCard
			system, images, err := catalog.ReadNDSSystem(s.ndsSystemFolder())
			if err != nil {
				return coreLoadSource{}, directCDPackageError("put bios7.bin, bios9.bin and firmware.bin in the BIOS folder of your Nintendo DS games folder")
			}
			card.System = system
			return coreLoadSource{size: int64(len(data)), body: bytes.NewReader(data), entry: &entry, nds: append(images, nds),
				activationBudget: max(5*time.Minute, CdImportBudget(nds.Size)),
				machine:          &protocol.LibraryMachineBinding{GameID: entry.GameID, NDSCard: &card}}, nil
		}
		if entry.CoreID == protocol.DreamcastCore || inspection.Descriptor.Target.ProgrammingProfile == protocol.DreamcastProfile {
			if !protocol.DeclaresDreamcast(inspection.Descriptor) || entry.HasMedia() {
				return coreLoadSource{}, directCDPackageError("select the DE25 CPU HDMI Dreamcast package")
			}
			gd, err = s.readDreamcast(ctx, entry.GameID, snap.directCD != nil)
			if err != nil {
				return coreLoadSource{}, err
			}
			return coreLoadSource{size: int64(len(data)), body: bytes.NewReader(data), entry: &entry, dreamcast: gd, activationBudget: max(5*time.Minute, CdImportBudget(gd.Size)),
				machine: &protocol.LibraryMachineBinding{GameID: entry.GameID, DreamcastImage: gd.Digest}}, nil
		}
		if protocol.DeclaresModel3(inspection.Descriptor) || inspection.Descriptor.Core.System == string(protocol.Model3Platform) {
			if !protocol.DeclaresModel3(inspection.Descriptor) || entry.HasMedia() || snap.directCD == nil {
				return coreLoadSource{}, directCDPackageError("select a DE25 Sega Model 3 package and supported ROM set")
			}
			m3, err = s.readModel3(ctx, entry.GameID)
			if err != nil {
				return coreLoadSource{}, err
			}
			return coreLoadSource{size: int64(len(data)), body: bytes.NewReader(data), entry: &entry, model3: m3, activationBudget: max(5*time.Minute, CdImportBudget(m3.Size)),
				machine: &protocol.LibraryMachineBinding{GameID: entry.GameID, Model3Image: m3.Digest}}, nil
		}
		if inspection.Descriptor.Format == 5 && entry.FirmwareRequired {
			return coreLoadSource{}, protocol.FirmwareAdmissionError("static packages contain sealed firmware; a later firmware upload is unsupported")
		}
		if entry.FirmwareRequired && inspection.Descriptor.Format != 4 && inspection.Descriptor.ROM == nil {
			return coreLoadSource{}, protocol.FirmwareAdmissionError("this package requires the retired household firmware slot")
		}
		if inspection.Descriptor.ROM != nil || inspection.Descriptor.Format == 4 {
			// Cartridge bytes are consumed by linking, never delivered again as media.
			// A PC/XT with uploaded firmware starts from its own disk or the
			// bundled FreeDOS disk, as a format-2 PC/XT does below.
			disk := entry
			uploadedROMWithDisks := protocol.DeclaresLaunchDisks(inspection.Descriptor)
			if inspection.Descriptor.Format == 3 {
				disk = s.pcxtStartDisk(inspection.Descriptor, entry)
			}
			if inspection.Descriptor.Format != 4 && inspection.Descriptor.ROM.Role != "cartridge" && !uploadedROMWithDisks {
				launchMedia, err = s.readCoreEntrySlots(ctx, inspection.Descriptor, disk)
				if err != nil {
					return coreLoadSource{}, err
				}
			}
			var initial *corepackage.InitialMedia
			remaining := launchMedia[:0]
			for _, m := range launchMedia {
				if initial == nil && (initialSTDisk(inspection.Descriptor, m) || initialPcxtDisk(inspection.Descriptor, m) || initialC64Disk(inspection.Descriptor, m)) {
					if initialC64Disk(inspection.Descriptor, m) {
						initial, err = snapshotFixedDisk(entry.GameID, m, protocol.C64DiskBytes, protocol.C64DiskInterface())
					} else if initialPcxtDisk(inspection.Descriptor, m) {
						initial, err = snapshotInitialPcxtDisk(disk.GameID, m)
					} else {
						initial, err = snapshotInitialSTDisk(entry.GameID, m)
					}
					closeErr := m.Close()
					if err = errors.Join(err, closeErr); err != nil {
						_ = closeCoreEntryMediaList(remaining)
						launchMedia = nil
						return coreLoadSource{}, err
					}
					continue
				}
				remaining = append(remaining, m)
			}
			launchMedia = remaining
			source, err := s.romLaunchSource(ctx, entry, inspection.Descriptor, data, initial)
			if err != nil {
				return coreLoadSource{}, err
			}
			if uploadedROMWithDisks && (entry.HasMedia() || onFolderDisc) {
				machine, budget, err := readDisks(ctx, inspection.Descriptor)
				if err != nil {
					return coreLoadSource{}, err
				}
				source.machine, source.activationBudget = machine, max(source.activationBudget, budget)
				source.hardDisk, source.floppies, source.cd = hardDisk, floppies, cd
			}
			expectedCartID := ""
			if snap.romSources != nil {
				expectedCartID = snap.romSources.cartID
				// The saved pair was revalidated before loading; a swap changes
				// only the cartridge expected for this one load.
				if replacementID, swapped := CartridgeFromContext(ctx, gameID); swapped {
					expectedCartID = replacementID
				}
			}
			if snap.romSources != nil && (entry.PackageID != snap.romSources.packageID ||
				source.biosMediaID != snap.romSources.biosID || source.romMediaID != expectedCartID) {
				return coreLoadSource{}, snapshotMismatch(launchSnapshotROMSourcesChanged)
			}
			return source, nil
		}
		if protocol.DeclaresPc386Machine(inspection.Descriptor) ||
			(protocol.DeclaresLaunchDisks(inspection.Descriptor) && (entry.HasMedia() || onFolderDisc)) {
			// The game keys the disk delta and any machine record. Every filled
			// slot is staged on the kit by digest and written by the runtime
			// before release, so nothing is inserted after the core starts.
			machine, budget, err := readDisks(ctx, inspection.Descriptor)
			if err != nil {
				return coreLoadSource{}, err
			}
			return coreLoadSource{activationBudget: budget, size: int64(len(data)), body: bytes.NewReader(data),
				entry: &entry, machine: machine, pc386: protocol.DeclaresPc386Machine(inspection.Descriptor), hardDisk: hardDisk, floppies: floppies, cd: cd}, nil
		}
		disk := s.pcxtStartDisk(inspection.Descriptor, entry)
		if snap.directCD != nil {
			var direct *coreEntryMedia
			var digest string
			direct, digest, err = s.readDirectCD(ctx, entry.GameID, inspection.Descriptor)
			if err == nil && direct != nil {
				direct.mediaID = digest
				launchMedia = []*coreEntryMedia{direct}
				entry.Media = []catalog.SlotMedia{{Unit: 0, Role: "blob", MediaID: digest}}
			}
		} else {
			launchMedia, err = s.readCoreEntrySlots(ctx, inspection.Descriptor, disk)
		}
		if err != nil {
			return coreLoadSource{}, err
		}
		// ROM-load is reset-only. Send the cartridge with the selected
		// package, leaving any removable slots for live delivery below.
		cartIndex := -1
		for i, m := range launchMedia {
			if !m.romLoad {
				continue
			}
			if cartIndex >= 0 || m.unit == nil || *m.unit != 0 || m.size < 1 || m.size > protocol.CoreMediaMaxBytes {
				return coreLoadSource{}, protocol.MediaUnitRequestError()
			}
			cartIndex = i
		}
		if cartIndex >= 0 {
			cartridge := launchMedia[cartIndex]
			image, readErr := io.ReadAll(io.LimitReader(cartridge, cartridge.size+1))
			if readErr != nil || int64(len(image)) != cartridge.size {
				return coreLoadSource{}, protocol.MediaUnitRequestError()
			}
			size, body, err := corepackage.ROMLoadStream(inspection, data, image, cartridge.mediaID)
			if err != nil {
				return coreLoadSource{}, canonicalError(protocol.CodeInvalidArchive, nil)
			}
			launchMedia = append(launchMedia[:cartIndex], launchMedia[cartIndex+1:]...)
			if err := cartridge.Close(); err != nil {
				return coreLoadSource{}, err
			}
			return coreLoadSource{activationBudget: 150 * time.Second, size: size, body: body,
				entry: &entry, romLoadSize: cartridge.size}, nil
		}
		var initial *corepackage.InitialMedia
		remaining := launchMedia[:0]
		for _, m := range launchMedia {
			if initial == nil && initialPcxtDisk(inspection.Descriptor, m) {
				var diskErr error
				initial, diskErr = snapshotInitialPcxtDisk(disk.GameID, m)
				closeErr := m.Close()
				if err = errors.Join(diskErr, closeErr); err != nil {
					_ = closeCoreEntryMediaList(remaining)
					launchMedia = nil
					return coreLoadSource{}, err
				}
				continue
			}
			remaining = append(remaining, m)
		}
		launchMedia = remaining
		if initial != nil {
			if transport, err := corepackage.WritePcxtInitialInput(corepackage.PcxtInitialInput{Package: data, Media: *initial}); err != nil {
				return coreLoadSource{}, canonicalError(protocol.CodeInvalidArchive, nil)
			} else {
				var machine *protocol.LibraryMachineBinding
				if protocol.DeclaresPcxtMachine(inspection.Descriptor) {
					machine = &protocol.LibraryMachineBinding{GameID: entry.GameID}
				}
				return coreLoadSource{activationBudget: 300 * time.Second, size: int64(len(transport)), body: bytes.NewReader(transport), entry: &entry, initialMedia: initial, machine: machine, pcxtFloppy: machine != nil}, nil
			}
		}
		if inspection.Descriptor.Format == 5 {
			return s.staticCoreLaunchSource(ctx, entry, inspection, data)
		}
		parts, err := s.composeVideoEntry(ctx, entry, inspection, data)
		if err != nil {
			return coreLoadSource{}, err
		}
		if parts != nil {
			transport, err := parts.Write(ctx)
			if err != nil {
				return coreLoadSource{}, videoPartUnavailable()
			}
			return coreLoadSource{size: int64(len(transport)), body: bytes.NewReader(transport), entry: &entry, partsComposition: &parts.Composition}, nil
		}
		slots, err := s.composeSlotEntry(ctx, entry, inspection, data)
		if err != nil {
			return coreLoadSource{}, err
		}
		if slots != nil {
			transport, err := slots.Write()
			if err != nil {
				return coreLoadSource{}, slotExpansionUnavailable()
			}
			return coreLoadSource{size: int64(len(transport)), body: bytes.NewReader(transport), entry: &entry, slotComposition: &slots.Composition}, nil
		}
		bundle, err := s.composeCoreEntry(ctx, entry, data)
		if err != nil {
			return coreLoadSource{}, err
		}
		initialized, sha, err := s.applyZX81MachineROM(ctx, inspection.Descriptor, data, bundle)
		if err != nil {
			return coreLoadSource{}, err
		}
		if initialized != nil {
			imageSHA = sha
			return initializedLaunchSource(entry, initialized, bundle), nil
		}
		if bundle != nil {
			var transport bytes.Buffer
			if err = bundle.Write(&transport); err != nil {
				return coreLoadSource{}, expansionError(err)
			}
			return coreLoadSource{size: int64(transport.Len()), body: bytes.NewReader(transport.Bytes()), entry: &entry, composition: &bundle.Composition}, nil
		}
		var machine *protocol.LibraryMachineBinding
		if protocol.DeclaresPerGameMachine(inspection.Descriptor) {
			machine = &protocol.LibraryMachineBinding{GameID: entry.GameID}
		}
		return coreLoadSource{size: int64(len(data)), body: bytes.NewReader(data), entry: &entry, machine: machine,
			pcxtFloppy: protocol.DeclaresPcxtMachine(inspection.Descriptor), machineModel: protocol.DeclaresMachineModel(inspection.Descriptor),
			typedMedia: misterTypedMedia(inspection.Descriptor, launchMedia)}, nil
	})
	status = retainImageSHA(status, imageSHA)
	response := protocol.CachedLaunchResponse{Status: status}
	if err != nil {
		return response, err
	}
	// The core load recorded execution. Keep a placement claim through
	// later media delivery. A failure before this return releases it.
	s.settlePlacementClaim(snap)
	if len(launchMedia) == 0 {
		return response, nil
	}
	if status.CorePackage == nil {
		return response, canonicalError(protocol.CodeInternal, nil)
	}
	for i, media := range launchMedia {
		launchMedia[i] = nil
		if media.unit != nil {
			// Other removable-media contracts insert after Start. Writable format-3
			// disks have already traveled with ROM activation before CPU release.
			dev := s.libraryDevelopmentMediaBinding(*status.CorePackage)
			unitBinding := protocol.MediaUnitBinding{PackageID: dev.PackageID, Generation: dev.Generation, Unit: *media.unit, Target: dev.Target, TargetID: dev.TargetID}
			mediaBudget := 150 * time.Second
			if u, ok := protocol.MediaUnit(status.CorePackage, *media.unit); ok && u.Interface == protocol.AtariStFloppyInterface() {
				mediaBudget = 300 * time.Second
			}
			mediaCtx, mediaCancel := context.WithTimeout(parent, max(s.uploadTimeout, mediaBudget))
			var unitStatus protocol.Status
			var unitErr error
			if u, ok := protocol.MediaUnit(status.CorePackage, *media.unit); ok && (u.Interface == protocol.AtariStFloppyInterface() || protocol.FloppyWriteUnitCapable(status.CorePackage, u)) {
				library := protocol.LibraryMediaBinding{MediaUnitBinding: unitBinding, GameID: entry.GameID, BaseMediaID: media.mediaID}
				unitStatus, unitErr = s.insertBoundMediaUnitLocked(mediaCtx, media.size, media.ReadCloser, unitBinding, &library)
			} else {
				unitStatus, unitErr = s.insertMediaUnitLocked(mediaCtx, media.size, media.ReadCloser, unitBinding)
			}
			mediaCancel()
			unitErr = errors.Join(unitErr, media.Close())
			if unitErr != nil {
				return s.recoverLibrarySlot(parent, unitStatus, unitErr)
			}
			status = s.retainKitSessionIdentity(unitBinding.Target, s.retainMediaUnitSessionIdentity(unitStatus, unitBinding))
			continue
		}
		binding := s.libraryDevelopmentMediaBinding(*status.CorePackage)
		binding.Stream, binding.Staged = media.stream, media.staged
		// The DE10 upstream-binary profiles and the ports behind the DE25
		// MiSTer shell keep cartridge saves per game.
		profile := status.CorePackage.ProgrammingProfile
		if media.stream && (profile == "mister-megadrive-v1" || profile == "mister-gameboy-v1" || profile == "mister-snes-v1" || profile == "mister-nes-v1" || profile == "mister-pce-v1" || profile == protocol.MegaCDProfile ||
			(profile == "mister-gba-v1" && (media.size == protocol.GbaRetailROMBytes || media.size == protocol.GbaFlashROMBytes)) ||
			protocol.MisterShellActive(status.CorePackage)) {
			binding.GameID, binding.BaseMediaID = entry.GameID, media.mediaID
		}
		if media.stream && protocol.MisterShellActive(status.CorePackage) {
			binding.Extension = media.extension
		}
		mediaCtx := ctx
		var mediaCancel context.CancelFunc
		if media.stream {
			// Staging/package activation use the normal upload deadline. Stream
			// delivery additionally covers the daemon's 120s owned media worker.
			mediaCtx, mediaCancel = context.WithTimeout(parent, max(budget, 150*time.Second))
		}
		mediaStatus, mediaErr := s.loadDevelopmentMediaReaderLocked(mediaCtx, media.size, media.ReadCloser, binding)
		if mediaCancel != nil {
			mediaCancel()
		}
		mediaErr = errors.Join(mediaErr, media.Close())
		if mediaErr != nil {
			return s.recoverLibrarySlot(parent, mediaStatus, mediaErr)
		}
		status = s.retainKitSessionIdentity(binding.Target, mediaStatus)
	}
	return protocol.CachedLaunchResponse{Status: retainImageSHA(status, imageSHA)}, nil
}

func (s *Service) retainKitSessionIdentity(target string, status protocol.Status) protocol.Status {
	s.executionMu.Lock()
	defer s.executionMu.Unlock()
	play, ok := s.plays[target]
	if !ok || status.CorePackage == nil || play.packageID != status.CorePackage.PackageID || play.packageGeneration != status.CorePackage.Generation {
		return status
	}
	if status.GameID == nil && play.gameID != "" {
		status.GameID = stringPtr(play.gameID)
	}
	if status.System == nil && play.system != "" {
		status.System = systemPtr(play.system)
	}
	if status.LastError == nil {
		status.LastError = play.packageRejection
	}
	return status
}

func initializedLaunchSource(entry catalog.CoreEntry, body []byte, bundle *corepackage.CompositionBundle) coreLoadSource {
	source := coreLoadSource{size: int64(len(body)), body: bytes.NewReader(body), entry: &entry}
	if bundle != nil {
		source.composition = &bundle.Composition
	}
	return source
}

func retainImageSHA(status protocol.Status, imageSHA string) protocol.Status {
	if imageSHA != "" && status.CorePackage != nil {
		status.CorePackage.ImageSHA256 = imageSHA
	}
	return status
}

func (s *Service) recoverLibrarySlot(parent context.Context, mediaStatus protocol.Status, mediaErr error) (protocol.CachedLaunchResponse, error) {
	cleanupParent := context.WithoutCancel(parent)
	cleanupCtx, cleanupCancel := serviceTimeout(cleanupParent, s.uploadTimeout)
	stopStatus, stopErr := s.stopLocked(cleanupCtx, cleanupParent, s.uploadTimeout, "")
	cleanupCancel()
	if stopErr != nil {
		recoveryErr := &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "library core media cleanup is not confirmed", Phase: "recovery"}
		s.executionMu.Lock()
		target, play := s.selectedKitPlayLocked()
		play.packageRejection = recoveryErr
		if play.execution == "" {
			play.execution = ExecutionFPGADevelopment
		}
		s.plays[target] = play
		s.executionMu.Unlock()
		if stopStatus.State != "" {
			mediaStatus = stopStatus
		}
		mediaStatus.LastError = recoveryErr
		mediaStatus.GameID, mediaStatus.System = nil, nil
		return protocol.CachedLaunchResponse{Status: mediaStatus}, errors.Join(recoveryErr, mediaErr, stopErr)
	}
	return protocol.CachedLaunchResponse{Status: stopStatus}, postMutationCoreMediaError(mediaErr)
}

func postMutationCoreMediaError(err error) error {
	var apiErr *protocol.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	classified := *apiErr
	classified.Phase = "recovery"
	return &classified
}

func (s *Service) libraryDevelopmentMediaBinding(packageStatus protocol.CorePackageStatus) protocol.DevelopmentMediaBinding {
	s.executionMu.Lock()
	target, _ := s.selectedKitPlayLocked()
	s.executionMu.Unlock()
	s.targetMu.RLock()
	targetID := targetByName(s.targets, target).TargetID
	s.targetMu.RUnlock()
	return protocol.DevelopmentMediaBinding{
		PackageID:  packageStatus.PackageID,
		Generation: packageStatus.Generation,
		Target:     target,
		TargetID:   targetID,
	}
}

type coreLoadSource struct {
	// activationBudget is a minimum target-load budget chosen from validated sources.
	activationBudget time.Duration
	initialMedia     *corepackage.InitialMedia
	romLoadSize      int64
	biosID           string
	biosMediaID      string
	biosSourceSize   int64
	romID            string
	romMediaID       string
	romMapSHA256     string
	romSourceSize    int64
	expansionID      string
	composition      *expansion.Composition
	partsComposition *expansion.PartsComposition
	// slotComposition is the v2 tuple the host linked for a multi-socket
	// shell; the target's independent composition must equal it.
	slotComposition   *expansion.SlotComposition
	staticComposition *expansion.StaticComposition
	size              int64
	body              io.Reader
	entry             *catalog.CoreEntry
	dreamcast         *catalog.PceCDImage
	model3            *catalog.PceCDImage
	nds               []*catalog.PceCDImage
	// typedMedia says a streamed file loads only as the type its extension
	// names, so the kit must read that extension.
	typedMedia bool
	// machine binds staged launch media to its library game.
	// hardDisk uploads that disk when the kit does not hold it yet.
	machine *protocol.LibraryMachineBinding
	// pcxtFloppy says the machine's unit 0 is the PC/XT floppy rather than
	// an ATA disk, from the package's declared machine interface.
	pcxtFloppy bool
	// machineModel says the machine is a family core with a fes.machine.model record.
	machineModel bool
	pc386        bool
	hardDisk     *hardDiskSource
	// floppies uploads floppy slots for their explicit drives (A: and/or B:).
	floppies []*floppySource
	// cd stages a cd entry's ISO/CUE disc for unit 3.
	cd *cdSource
}

// stopRejectedCore owns recovery when package activation cannot be accepted,
// including an earlier host executor whose cleanup failed after target success.
// Caller holds lifecycle admission.
func (s *Service) stopRejectedCore(ctx context.Context) (protocol.Status, error) {
	return s.stopRejectedCoreWithAdmission(ctx, false)
}

// Activation cleanup retains ordinary admission; only explicit Stop ignores the
// observation backoff timer. All target validation and recovery steps are shared.
func (s *Service) stopRejectedCoreWithAdmission(ctx context.Context, explicitStop bool) (protocol.Status, error) {
	return s.stopRejectedKitCoreWithAdmission(ctx, explicitStop, "")
}

// stopRejectedKitCoreWithAdmission resolves only the named kit's retained
// rejection.
func (s *Service) stopRejectedKitCore(ctx context.Context, target string) (protocol.Status, error) {
	return s.stopRejectedKitCoreWithAdmission(ctx, false, target)
}

func (s *Service) stopRejectedKitCoreWithAdmission(ctx context.Context, explicitStop bool, target string) (protocol.Status, error) {
	if target == "" {
		s.executionMu.Lock()
		target, _ = s.selectedKitPlayLocked()
		s.executionMu.Unlock()
	}
	scopedOtherKit := target != s.SessionTargetName()
	if scopedOtherKit {
		ctx = WithSessionTarget(ctx, target)
	}
	s.targetMu.RLock()
	_, protocolClient := s.targetClients[target].(*targetclient.Client)
	s.targetMu.RUnlock()
	if protocolClient {
		admit := s.refreshTargetAdmission
		if explicitStop && !scopedOtherKit {
			admit = s.refreshStopAdmission
		}
		if _, err := admit(ctx); err != nil {
			if explicitStop {
				return protocol.Status{}, stopAdmissionError(err)
			}
			return protocol.Status{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
		}
	}
	s.targetMu.RLock()
	defer s.targetMu.RUnlock()
	client := s.targetClients[target]
	if client == nil {
		return protocol.Status{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	status, err := client.Status(ctx)
	if err != nil || !validRecoveredDevelopmentStatus(status) || status.CorePackage != nil {
		status, err = client.Stop(ctx)
		if err != nil || !validRecoveredDevelopmentStatus(status) || status.CorePackage != nil {
			status, err = client.Status(ctx)
		}
	}
	s.executionMu.Lock()
	play := s.plays[target]
	rejection := play.packageRejection
	s.executionMu.Unlock()
	if err != nil || !validRecoveredDevelopmentStatus(status) || status.CorePackage != nil {
		status.LastError = rejection
		return status, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "core package recovery is not confirmed", Phase: "recovery"}
	}
	s.executionMu.Lock()
	delete(s.plays, target)
	if target == s.selectedTarget {
		s.selectedTargetReconciled = true
		s.selectedTargetRepairAllowed = false
	}
	s.executionMu.Unlock()
	return status, nil
}
