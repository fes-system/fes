package fogcast

import (
	"context"
	"errors"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (s *Service) directCDEntry(ctx context.Context, game catalog.Game) (catalog.CoreEntry, error) {
	core, profile, name, bios := "mister.pce", "mister-pce-v1", "MiSTer PC Engine", s.pceCDSystemCard
	media := "disc"
	switch game.System {
	case protocol.MegaCDPlatform:
		core, profile, name, bios = "mister.megacd", protocol.MegaCDProfile, "MiSTer Sega CD", s.megaCDBIOS
	case protocol.NeoGeoPlatform:
		core, profile, name, bios, media = "mister.neogeo", "de25-mister-shell-v1", "MiSTer Neo Geo", s.neoGeoBIOS, "cartridge"
	}
	if bios == "" {
		return catalog.CoreEntry{}, protocol.FirmwareAdmissionError("configure firmware for " + name)
	}
	if game.Kind != catalog.SourceKindRaw || game.State != catalog.SourceStateAvailable ||
		!game.RootOnline || !directMediaFile(game) {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeROMNotFound, nil)
	}
	if s.corePackages == nil {
		return catalog.CoreEntry{}, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	packages, err := s.corePackages.List(ctx)
	if err != nil {
		return catalog.CoreEntry{}, installedCoreError(err)
	}
	entry := catalog.CoreEntry{GameID: game.ID, Title: game.Title, CoreID: core}
	for _, p := range packages {
		d := p.Descriptor
		if d.Core.ID == entry.CoreID && d.Target.ProgrammingProfile == profile &&
			d.Format == 2 && protocol.RequiresCoreMedia(d) {
			if entry.PackageID != "" {
				return catalog.CoreEntry{}, directCDPackageError("install only one " + name + " package")
			}
			entry.PackageID = p.PackageID
		}
	}
	if entry.PackageID == "" {
		return catalog.CoreEntry{}, directCDPackageError("install the " + name + " package to launch this " + media)
	}
	return entry, nil
}

// directMediaFile is a game file its platform's direct launch reads.
func directMediaFile(game catalog.Game) bool {
	if game.System == protocol.NeoGeoPlatform {
		return catalog.IsNeoGeoCartridge(game.RelativePath)
	}
	return catalog.IsPceCDImage(game.RelativePath)
}

func directCDPackageError(message string) error {
	return &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Phase: "prepare", Message: message}
}

func (s *Service) readDirectCD(ctx context.Context, id string) (*coreEntryMedia, string, error) {
	game, err := s.Game(ctx, id)
	if err != nil {
		return nil, "", err
	}
	root, ok := s.libraryRoot(game.LibraryID)
	if !ok || !protocol.IsDirectMediaPlatform(root.System) || game.System != root.System ||
		game.Kind != catalog.SourceKindRaw || game.State != catalog.SourceStateAvailable ||
		!game.RootOnline || !directMediaFile(game) {
		return nil, "", canonicalError(protocol.CodeROMNotFound, nil)
	}
	open, bios, what := catalog.OpenPceCD, s.pceCDSystemCard, "CD disc"
	switch game.System {
	case protocol.MegaCDPlatform:
		open, bios = catalog.OpenMegaCD, s.megaCDBIOS
	case protocol.NeoGeoPlatform:
		open, bios, what = catalog.OpenNeoGeo, s.neoGeoBIOS, "Neo Geo cartridge"
	}
	image, err := open(ctx, root.Path, game.RelativePath, bios)
	if errors.Is(err, catalog.ErrPceCHDUnavailable) {
		return nil, "", directCDPackageError(err.Error())
	}
	if err != nil {
		return nil, "", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
			Message: "could not prepare " + what + " and BIOS", Cause: err}
	}
	return &coreEntryMedia{ReadCloser: image, size: image.Size, stream: true}, image.Digest, nil
}
