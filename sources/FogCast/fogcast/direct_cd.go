package fogcast

import (
	"context"
	"errors"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func (s *Service) directCDEntry(ctx context.Context, game catalog.Game) (catalog.CoreEntry, error) {
	core, profile, name, bios := "mister.pce", "mister-pce-v1", "MiSTer PC Engine", s.pceCDSystemCard
	if game.System == protocol.MegaCDPlatform {
		core, profile, name, bios = "mister.megacd", protocol.MegaCDProfile, "MiSTer Sega CD", s.megaCDBIOS
	}
	if game.System == protocol.PsxPlatform {
		core, profile, name, bios = protocol.MisterPsxCore, protocol.MisterShellProfile, "MiSTer PSX", s.psxBIOS
	}
	if bios == "" {
		return catalog.CoreEntry{}, protocol.FirmwareAdmissionError("configure firmware for " + name)
	}
	if game.Kind != catalog.SourceKindRaw || game.State != catalog.SourceStateAvailable ||
		!game.RootOnline || !catalog.IsPceCDImage(game.RelativePath) {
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
			d.Format == 2 && directCDPackageTakesDisc(d) {
			if entry.PackageID != "" {
				return catalog.CoreEntry{}, directCDPackageError("install only one " + name + " package")
			}
			entry.PackageID = p.PackageID
		}
	}
	if entry.PackageID == "" {
		return catalog.CoreEntry{}, directCDPackageError("install the " + name + " package to launch this disc")
	}
	return entry, nil
}

// directCDPackageTakesDisc accepts an application that requires its media,
// or a MiSTer shell port that streams its files, as the PSX port does.
func directCDPackageTakesDisc(d corepackage.Descriptor) bool {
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

func (s *Service) readDirectCD(ctx context.Context, id string) (*coreEntryMedia, string, error) {
	game, err := s.Game(ctx, id)
	if err != nil {
		return nil, "", err
	}
	root, ok := s.libraryRoot(game.LibraryID)
	if !ok || !protocol.IsDirectCDPlatform(root.System) || game.System != root.System ||
		game.Kind != catalog.SourceKindRaw || game.State != catalog.SourceStateAvailable ||
		!game.RootOnline || !catalog.IsPceCDImage(game.RelativePath) {
		return nil, "", canonicalError(protocol.CodeROMNotFound, nil)
	}
	open, bios := catalog.OpenPceCD, s.pceCDSystemCard
	if game.System == protocol.MegaCDPlatform {
		open, bios = catalog.OpenMegaCD, s.megaCDBIOS
	}
	if game.System == protocol.PsxPlatform {
		open, bios = catalog.OpenPsxCD, s.psxBIOS
	}
	image, err := open(ctx, root.Path, game.RelativePath, bios)
	if errors.Is(err, catalog.ErrPceCHDUnavailable) {
		return nil, "", directCDPackageError(err.Error())
	}
	if err != nil {
		return nil, "", &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
			Message: "could not prepare CD disc and BIOS", Cause: err}
	}
	return &coreEntryMedia{ReadCloser: image, size: image.Size, stream: true}, image.Digest, nil
}
