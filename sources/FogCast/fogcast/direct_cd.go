package fogcast

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

// When both board variants are installed, defer the choice until placement
// has bound the launch to its actual kit. Package IDs stay fixed throughout.
type directCDSelection struct {
	catalog.CoreEntry
	packages map[string]catalog.CoreEntry // programming profile to installed core and package
	ndsCard  *protocol.NDSCard
}

func pceISO(game catalog.Game) bool {
	return game.System == protocol.PceCDPlatform && protocol.MediaExtension(game.RelativePath) == "iso"
}

func de25PCE(d corepackage.Descriptor) bool {
	return d.Core.ID == protocol.MisterFesPCECore && d.Target.ProgrammingProfile == protocol.MisterShellProfile &&
		d.ABI.ID == "fes.mister-shell" && d.ABI.Major == 1
}

func (s *Service) directCDEntry(ctx context.Context, game catalog.Game) (directCDSelection, error) {
	core, profile, name, bios := "mister.pce", "mister-pce-v1", "PC Engine", ""
	media := "disc"
	s.awaitSystemBIOS(ctx, game.System)
	switch game.System {
	case protocol.PceCDPlatform:
		bios = s.pceCDSystemCardFile()
		if bios == "" {
			return directCDSelection{}, MissingSystemBIOS(game.System)
		}
		if pceISO(game) {
			name = "DE25 PC Engine"
		}
	case protocol.MegaCDPlatform:
		core, profile, name, bios = protocol.MisterMegaCDCore, protocol.MegaCDProfile, "MiSTer Sega CD", s.megaCDBIOSFile()
	case protocol.Sega32XPlatform:
		// The launch names any of its boot ROMs that is missing.
		core, profile, name, media = protocol.MisterMegaCDCore, protocol.MisterShellProfile, "Sega 32X", "cartridge"
	case protocol.NeoGeoPlatform:
		core, profile, name, bios, media = "mister.neogeo", protocol.MisterShellProfile, "MiSTer Neo Geo", s.neoGeoBIOSDir(), "cartridge"
	case protocol.N64Platform:
		core, profile, name, bios, media = protocol.MisterN64Core, protocol.MisterShellProfile, "MiSTer N64", s.n64BootDir(), "cartridge"
	case protocol.DreamcastPlatform:
		core, profile, name, bios = protocol.DreamcastCore, protocol.DreamcastProfile, "Dreamcast", s.dreamcastBIOSFile()
	case protocol.Model3Platform:
		core, profile, name, media = protocol.Model3Core, protocol.Model3Profile, "Sega Model 3", "arcade set"
	case protocol.PsxPlatform:
		core, profile, name, bios = protocol.MisterPsxCore, protocol.MisterShellProfile, "MiSTer PSX", s.psxBIOSFile()
	}
	if bios == "" && game.System != protocol.ArcadePlatform && game.System != protocol.Model3Platform && game.System != protocol.Sega32XPlatform {
		if _, ok := protocol.SystemBIOSFor(game.System); ok {
			return directCDSelection{}, MissingSystemBIOS(game.System)
		}
		return directCDSelection{}, protocol.FirmwareAdmissionError("configure firmware for " + name)
	}
	if game.Kind != catalog.SourceKindRaw || game.State != catalog.SourceStateAvailable ||
		!game.RootOnline || !directMediaFile(game) {
		return directCDSelection{}, canonicalError(protocol.CodeROMNotFound, nil)
	}
	if game.System == protocol.ArcadePlatform {
		root, game, ok := s.gameSource(game)
		if !ok {
			return directCDSelection{}, canonicalError(protocol.CodeROMNotFound, nil)
		}
		id, err := catalog.ArcadeCoreID(root.Path, game.RelativePath)
		if err != nil {
			return directCDSelection{}, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
				Message: "could not read the arcade game: " + err.Error(), Cause: err}
		}
		core, profile, name, media = id, protocol.MisterShellProfile, id, "arcade game"
	}
	if s.corePackages == nil {
		return directCDSelection{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	packages, err := s.corePackages.List(ctx)
	if err != nil {
		return directCDSelection{}, installedCoreError(err)
	}
	entry := directCDSelection{packages: make(map[string]catalog.CoreEntry)}
	for _, p := range packages {
		d := p.Descriptor
		got := d.Target.ProgrammingProfile
		match := d.Core.ID == core && got == profile
		switch game.System {
		case protocol.PceCDPlatform:
			// Only the DE25 port has a single-track ISO slot.
			match = de25PCE(d) || (match && !pceISO(game))
		case protocol.MegaCDPlatform:
			match = match || (d.Core.ID == core && got == protocol.MisterShellProfile &&
				d.ABI.ID == "fes.mister-shell" && d.ABI.Major == 1 && d.ABI.Minor >= 6)
		case protocol.Model3Platform:
			match = protocol.DeclaresModel3(d)
		}
		if !match || (d.Format != 2 && d.Format != 6) || !directCDPackageTakesDisc(d) {
			continue
		}
		if game.System == protocol.Sega32XPlatform && !towerCartridgePort(d) {
			continue
		}
		if _, exists := entry.packages[got]; exists {
			return directCDSelection{}, directCDPackageError("install only one " + name + " package per board")
		}
		entry.CoreEntry = catalog.CoreEntry{GameID: game.ID, Title: game.Title, CoreID: d.Core.ID, PackageID: p.PackageID}
		entry.packages[got] = entry.CoreEntry
	}
	if entry.PackageID == "" {
		if game.System == protocol.PceCDPlatform {
			message := "install the CD-capable mister.fes-pce package for DE25"
			if !pceISO(game) {
				message += " or mister.pce for DE10"
			}
			return directCDSelection{}, directCDPackageError(message)
		}
		return directCDSelection{}, directCDPackageError("install the " + name + " package to launch this " + media)
	}
	return entry, nil
}

// The caller holds lifecycle admission and has revalidated the launch snapshot.
func (s *Service) boundDiscEntry(ctx context.Context, selection *directCDSelection) (catalog.CoreEntry, error) {
	entry := selection.CoreEntry
	if len(selection.packages) == 1 {
		return entry, nil
	}
	s.targetMu.RLock()
	client, _ := s.selectedClientLocked()
	s.targetMu.RUnlock()
	provider, ok := client.(targetCapabilitiesClient)
	if !ok {
		return catalog.CoreEntry{}, directCDPackageError("the target must report its programming profiles to select a disc package")
	}
	caps, err := provider.Capabilities(ctx)
	if err != nil {
		return catalog.CoreEntry{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	entry.PackageID = ""
	for _, profile := range caps.ProgrammingProfiles {
		if candidate, ok := selection.packages[profile]; ok {
			if entry.PackageID != "" && entry.PackageID != candidate.PackageID {
				return catalog.CoreEntry{}, directCDPackageError("more than one disc package matches this target")
			}
			entry = candidate
		}
	}
	if entry.PackageID == "" {
		return catalog.CoreEntry{}, directCDPackageError("no installed disc package matches this target")
	}
	return entry, nil
}

// directMediaFile is a game file its platform's direct launch reads.
func directMediaFile(game catalog.Game) bool {
	switch game.System {
	case protocol.Sega32XPlatform:
		return protocol.MediaExtension(game.RelativePath) == "32x"
	case protocol.DreamcastPlatform:
		return catalog.IsDreamcastImage(game.RelativePath)
	case protocol.Model3Platform:
		return catalog.IsModel3Set(game.RelativePath)
	case protocol.NeoGeoPlatform:
		return catalog.IsNeoGeoCartridge(game.RelativePath)
	case protocol.N64Platform:
		return catalog.IsN64Cartridge(game.RelativePath)
	case protocol.ArcadePlatform:
		return catalog.IsArcadeGame(game.RelativePath)
	}
	return pceISO(game) || catalog.IsPceCDImage(game.RelativePath)
}

// directCDPackageTakesDisc accepts an application that requires its media,
// or a MiSTer shell port that streams its files, as the PSX, Neo Geo and N64 ports do.
func directCDPackageTakesDisc(d corepackage.Descriptor) bool {
	if d.Core.ID == protocol.DreamcastCore {
		return protocol.DeclaresDreamcast(d)
	}
	if protocol.DeclaresModel3(d) {
		return true
	}
	if d.ABI.ID == "fes.mister-shell" {
		for _, capability := range protocol.DeclaredCoreMediaCapabilities(d) {
			if capability.Interface == protocol.MediaStreamInterface() {
				return true
			}
		}
		return false
	}
	return protocol.RequiresCoreMedia(d)
}

func directCDPackageError(message string) error {
	return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Phase: "prepare", Message: message}
}

// stageDreamcast returns the kit's copy of the game's disc with its firmware, or
// of the firmware alone, and makes one when the kit has none.
func (s *Service) stageDreamcast(ctx context.Context, id string, disc bool) (protocol.DiskImageStatus, error) {
	var none protocol.DiskImageStatus
	s.awaitSystemBIOS(ctx, protocol.DreamcastPlatform)
	bios, flash := s.dreamcastBIOSFile(), s.dreamcastFlashFile()
	if bios == "" {
		return none, MissingSystemBIOS(protocol.DreamcastPlatform)
	}
	var folder, name string
	if disc {
		game, err := s.Game(ctx, id)
		if err != nil {
			return none, err
		}
		root, game, ok := s.gameSource(game)
		if !ok || root.System != protocol.DreamcastPlatform || game.System != root.System || game.Kind != catalog.SourceKindRaw || !game.RootOnline || game.State != catalog.SourceStateAvailable || !directMediaFile(game) {
			return none, canonicalError(protocol.CodeROMNotFound, nil)
		}
		folder, name = root.Path, game.RelativePath
	}
	image, err := catalog.OpenDreamcast(folder, name, bios, flash)
	if errors.Is(err, dreamcast.ErrJapanOnlyBIOS) {
		return none, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true, Message: err.Error(), Cause: err}
	}
	if err != nil {
		return none, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare", Message: err.Error(), Cause: err}
	}
	defer image.Close()
	source, err := image.SourceKey(ctx)
	if err != nil {
		return none, discPrepareError(err)
	}
	return s.stageDisc(ctx, id, source, image.Size, func() (io.ReadCloser, error) { return io.NopCloser(image), nil })
}

func (s *Service) readModel3(ctx context.Context, id string) (*catalog.PceCDImage, error) {
	game, err := s.Game(ctx, id)
	if err != nil {
		return nil, err
	}
	root, game, ok := s.gameSource(game)
	if !ok || !catalog.HoldsModel3(root.System) || game.System != protocol.Model3Platform ||
		game.Kind != catalog.SourceKindRaw || !game.RootOnline || game.State != catalog.SourceStateAvailable ||
		!directMediaFile(game) {
		return nil, canonicalError(protocol.CodeROMNotFound, nil)
	}
	image, err := catalog.OpenModel3(ctx, root.Path, game.RelativePath)
	if err != nil {
		return nil, &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare", Message: err.Error(), Cause: err}
	}
	return image, nil
}

func (s *Service) readDirectCD(ctx context.Context, id string, core corepackage.Descriptor) (*coreEntryMedia, string, error) {
	game, err := s.Game(ctx, id)
	if err != nil {
		return nil, "", err
	}
	root, game, ok := s.gameSource(game)
	if !ok || !protocol.IsDirectMediaPlatform(root.System) || game.System != root.System ||
		game.Kind != catalog.SourceKindRaw || game.State != catalog.SourceStateAvailable ||
		!game.RootOnline || !directMediaFile(game) {
		return nil, "", canonicalError(protocol.CodeROMNotFound, nil)
	}
	var open func(context.Context, string, string, string) (*catalog.PceCDImage, error)
	var bios, what string
	s.awaitSystemBIOS(ctx, game.System)
	switch game.System {
	case protocol.PceCDPlatform:
		if pceISO(game) {
			if !de25PCE(core) {
				return nil, "", directCDPackageError("select the DE25 PC Engine package for a data ISO")
			}
			return s.readPceISO(ctx, id, root.Path, game.RelativePath)
		}
		if !de25PCE(core) && core.Core.ID != "mister.pce" {
			return nil, "", directCDPackageError("select a PC Engine CD package")
		}
		// The DE25 drive selects the FESPCD2 track table by this private
		// extension. The DE10 profile already identifies the transport.
		openDisc, extension := catalog.OpenPceCD, ""
		if de25PCE(core) {
			openDisc, extension = catalog.OpenPceCDPositions, "pcd"
		}
		image, err := openDisc(root.Path, game.RelativePath, s.pceCDSystemCardFile())
		if err != nil {
			return nil, "", discPrepareError(err)
		}
		return s.stagedDiscMedia(ctx, id, image, nil, extension)
	case protocol.MegaCDPlatform:
		image, err := catalog.OpenMegaCD(root.Path, game.RelativePath, s.discBIOSFile(game.System, s.megaCDBIOS, root.Path, game.RelativePath))
		if err != nil {
			return nil, "", discPrepareError(err)
		}
		prefix, err := megaCDBootPrefix(core, s.awaitMisterBootFiles(ctx, core, protocol.MediaExtension(game.RelativePath), game.System), game.RelativePath, image.Size)
		if err != nil {
			image.Close()
			return nil, "", err
		}
		return s.stagedDiscMedia(ctx, id, image, prefix, "")
	case protocol.Sega32XPlatform:
		if !towerCartridgePort(core) {
			return nil, "", directCDPackageError("the installed Mega-CD package cannot load 32X cartridges")
		}
		image, err := catalog.OpenSega32X(ctx, root.Path, game.RelativePath)
		if err != nil {
			return nil, "", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
				Message: "could not prepare 32X cartridge: " + err.Error(), Cause: err}
		}
		media, err := withMisterBootROMs(core, s.awaitMisterBootFiles(ctx, core, "32x", game.System), &coreEntryMedia{
			ReadCloser: image, size: image.Size, stream: true, extension: "32x"})
		if err != nil {
			image.Close()
			return nil, "", err
		}
		return media, image.Digest, nil
	case protocol.NeoGeoPlatform:
		bios := s.neoGeoBIOSDir()
		var fwSlot *corepackage.FirmwareSlotDescriptor
		if core.Format == 6 && core.Firmware != nil {
			for i := range core.Firmware.Slots {
				if core.Firmware.Slots[i].Delivery == "mister-neogeo-pack" {
					fwSlot = &core.Firmware.Slots[i]
					if p := s.misterBootROMs[fwSlot.ID]; p != "" {
						bios = p
					}
					break
				}
			}
		}
		if fwSlot != nil {
			slot := *fwSlot
			open = func(ctx context.Context, root, cart, biosDir string) (*catalog.PceCDImage, error) {
				return catalog.OpenNeoGeoWithSlot(ctx, root, cart, biosDir, slot)
			}
		} else {
			open = catalog.OpenNeoGeo
		}
		what = "Neo Geo cartridge and BIOS"
		image, err := open(ctx, root.Path, game.RelativePath, bios)
		if err != nil {
			return nil, "", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
				Message: "could not prepare " + what + ": " + err.Error(), Cause: err}
		}
		return &coreEntryMedia{ReadCloser: image, size: image.Size, stream: true}, image.Digest, nil
	case protocol.N64Platform:
		open, bios, what = catalog.OpenN64, s.n64BootDir(), "N64 cartridge and boot ROM"
	case protocol.DreamcastPlatform, protocol.Model3Platform:
		return nil, "", canonicalError(protocol.CodeUnsupportedOperation, nil)
	case protocol.PsxPlatform:
		disc, err := s.stagePsxDisc(ctx, id, root.Path, game.RelativePath)
		if err != nil {
			return nil, "", err
		}
		return &coreEntryMedia{ReadCloser: http.NoBody, size: disc.Size, stream: true, staged: true}, disc.SHA256, nil
	case protocol.ArcadePlatform:
		open = func(ctx context.Context, root, mra, _ string) (*catalog.PceCDImage, error) {
			return catalog.OpenArcade(ctx, root, mra, core.Core.ID, protocol.DeclaresArcadeRotation(core), s.arcadeBIOSFolders)
		}
		bios, what = "", "arcade game"
	}
	image, err := open(ctx, root.Path, game.RelativePath, bios)
	if err != nil {
		if missing := arcadeZipRefusal(err); missing != nil {
			return nil, "", missing
		}
		return nil, "", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
			Message: "could not prepare " + what + ": " + err.Error(), Cause: err}
	}
	return &coreEntryMedia{ReadCloser: image, size: image.Size, stream: true}, image.Digest, nil
}

// stagedDiscMedia has the kit hold the disc, with the boot ROMs in prefix
// before it, and returns the media that names the kit's copy. It closes image.
func (s *Service) stagedDiscMedia(ctx context.Context, id string, image *catalog.PceCDImage, prefix []byte, extension string) (*coreEntryMedia, string, error) {
	defer image.Close()
	disc, err := s.stageOpenDisc(ctx, id, image, prefix)
	if err != nil {
		return nil, "", err
	}
	return &coreEntryMedia{ReadCloser: http.NoBody, size: disc.Size, stream: true, staged: true, extension: extension}, disc.SHA256, nil
}

func (s *Service) readPceISO(ctx context.Context, id, root, name string) (*coreEntryMedia, string, error) {
	card, err := readMisterBootROMWithSizes(s.pceCDSystemCardFile(), []int64{catalog.PceSystemCardBytes})
	if err != nil {
		return nil, "", MissingSystemBIOS(protocol.PceCDPlatform)
	}
	prefix := encodeMisterBootPrefix([]resolvedBootFile{{index: 0, data: card}})
	image, err := catalog.OpenPceISO(root, name, protocol.PceCDMaxBytes-int64(len(prefix)))
	if err != nil {
		return nil, "", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
			Message: "could not prepare PC Engine data disc: " + err.Error(), Cause: err}
	}
	return s.stagedDiscMedia(ctx, id, image, prefix, "iso")
}

// The DE25 port accepts the master and slave ROMs together on file 6.
// They precede the disc, and its own digest still binds it and its BRAM.
func megaCDBootPrefix(core corepackage.Descriptor, files map[string]string, name string, discBytes int64) ([]byte, error) {
	if core.Format != 6 || core.Firmware == nil || core.Core.ID != protocol.MisterMegaCDCore ||
		core.ABI.ID != "fes.mister-shell" || core.Target.ProgrammingProfile != protocol.MisterShellProfile {
		return nil, nil
	}
	if !towerFirmware(core.Firmware.Slots) {
		return nil, directCDPackageError("expected a paired Sega 32X firmware slot")
	}
	prefix, err := misterBootPrefix(core, files, protocol.MediaExtension(name))
	if err != nil {
		return nil, err
	}
	if len(prefix) != 0 && discBytes > protocol.PceCDMaxBytes-int64(len(prefix)) {
		return nil, directCDPackageError("Sega CD disc and 32X firmware exceed the disc stream limit")
	}
	return prefix, nil
}

func towerCartridgePort(d corepackage.Descriptor) bool {
	return d.Format == 6 && d.Core.ID == protocol.MisterMegaCDCore &&
		d.Target.ProgrammingProfile == protocol.MisterShellProfile &&
		d.ABI.ID == "fes.mister-shell" && d.ABI.Major == 1 && d.ABI.Minor >= 6 &&
		d.Firmware != nil && len(d.Firmware.Slots) == 2 && towerFirmware(d.Firmware.Slots)
}

// Each extension has exactly one ordered file-6 transfer. The vector ROM
// is required only on the cartridge bus and must never reach the CD loader.
func towerFirmware(slots []corepackage.FirmwareSlotDescriptor) bool {
	if len(slots) < 1 || len(slots) > 2 {
		return false
	}
	for i, slot := range slots {
		if slot.Delivery != "mister-ioctl" || slot.RegionKeyed || len(slot.Files) != i+2 {
			return false
		}
		if i == 0 {
			if slot.ID != "sega32x" || slot.Required || !slices.Equal(slot.WhenExtensions, []string{".cue", ".chd"}) {
				return false
			}
		} else if slot.ID != "sega32xcart" || !slot.Required || !slices.Equal(slot.WhenExtensions, []string{".32x"}) {
			return false
		}
		for j, file := range slot.Files {
			role := [...]string{"master", "slave", "vector"}[j]
			size := [...]int64{2048, 1024, 256}[j]
			if file.Role != role || file.TargetIndex != 6 || !slices.Equal(file.Sizes, []int64{size}) {
				return false
			}
		}
	}
	return true
}
