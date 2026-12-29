// SPDX-License-Identifier: GPL-3.0-or-later
package fogcast

import (
	"context"
	"io"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// NDSLaunchRequest binds an explicit DS selection to one library game.
type NDSLaunchRequest struct {
	GameID, PackageID, Target string
	Card                      protocol.NDSCard
}

// LaunchNDS starts a single selected card using the ordinary library lifecycle.
// Generic catalog launches remain disabled for this platform.
func (s *Service) LaunchNDS(ctx context.Context, req NDSLaunchRequest) (protocol.CachedLaunchResponse, error) {
	if !protocol.ValidMediaGameID(req.GameID) || protocol.ValidateDigest(req.PackageID) != nil || !req.Card.Valid() || req.Card.System != (protocol.NDSSystem{}) {
		return protocol.CachedLaunchResponse{}, canonicalError(protocol.CodeBadRequest, nil)
	}
	return s.launchOn(ctx, req.GameID, req.Target, nil, &req)
}

func (s *Service) ndsEntry(ctx context.Context, req NDSLaunchRequest) (directCDSelection, error) {
	game, err := s.catalog.Game(ctx, req.GameID)
	if err != nil || game.ID != req.GameID || game.System != protocol.NDSPlatform || !game.RootOnline ||
		game.State != catalog.SourceStateAvailable || game.Kind != catalog.SourceKindRaw {
		return directCDSelection{}, canonicalError(protocol.CodeROMNotFound, nil)
	}
	inspection, err := s.installedCoreInspection(ctx, req.PackageID)
	if err != nil {
		return directCDSelection{}, err
	}
	if inspection.PackageID != req.PackageID || !protocol.DeclaresNDS(inspection.Descriptor) {
		return directCDSelection{}, directCDPackageError("select the matching DE25 Nintendo DS package")
	}
	entry := catalog.CoreEntry{GameID: game.ID, Title: game.Title, CoreID: inspection.Descriptor.Core.ID, PackageID: req.PackageID}
	return directCDSelection{CoreEntry: entry,
		packages: map[string]catalog.CoreEntry{protocol.NDSProfile: entry}, ndsCard: &req.Card}, nil
}

func (s *Service) ndsSource(ctx context.Context, gameID string) (catalog.Game, catalog.Root, error) {
	game, err := s.Game(ctx, gameID)
	if err != nil {
		return catalog.Game{}, catalog.Root{}, err
	}
	root, ok := s.libraryRoot(game.LibraryID)
	if !ok || game.ID != gameID {
		return catalog.Game{}, catalog.Root{}, canonicalError(protocol.CodeROMNotFound, nil)
	}
	return game, root, nil
}

// NDSGame returns the exact catalog row used to compute its card identity.
// No firmware, package or target is opened while choosing a game.
func (s *Service) NDSGame(ctx context.Context, gameID string) (catalog.Game, string, error) {
	game, root, err := s.ndsSource(ctx, gameID)
	if err != nil {
		return catalog.Game{}, "", err
	}
	digest, err := catalog.NDSCardSHA256(ctx, root, game)
	if err != nil {
		if ctx.Err() != nil {
			return catalog.Game{}, "", ctx.Err()
		}
		return catalog.Game{}, "", canonicalError(protocol.CodeDigestMismatch, nil)
	}
	return game, digest, nil
}

func (s *Service) readNDSCard(ctx context.Context, gameID, digest string) (*catalog.PceCDImage, error) {
	game, root, err := s.ndsSource(ctx, gameID)
	if err != nil {
		return nil, err
	}
	card, err := catalog.OpenNDSCard(ctx, root, game, digest)
	if err != nil {
		return nil, canonicalError(protocol.CodeDigestMismatch, err)
	}
	return card, nil
}

type ndsCardClient interface {
	StageNDSCard(context.Context, string, int64, io.Reader) (protocol.DiskImageStatus, error)
}

func stageNDSImage(ctx context.Context, client machineCoreClient, image *catalog.PceCDImage) error {
	uploader, ok := client.(ndsCardClient)
	if !ok {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	status, err := client.DiskImage(ctx, image.Digest)
	if err != nil {
		return kitDiskStagingError(err)
	}
	if !status.Staged || status.SHA256 != image.Digest || status.Size != image.Size {
		status, err = uploader.StageNDSCard(ctx, image.Digest, image.Size, image)
		if err != nil {
			return kitDiskStagingError(err)
		}
	}
	if !status.Staged || status.SHA256 != image.Digest || status.Size != image.Size {
		return canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	return nil
}

// The DS status has no card digest. Never infer a successful replacement
// from a status poll after losing the launch reply.
func ndsSessionMatches(status, prior protocol.Status) bool {
	p, identity := status.CorePackage, status.RuntimeInput
	return protocol.NDSActive(p) && p.PersistenceMode == "persistent" &&
		identity != nil && identity.Validate() == nil && identity.Kind == protocol.RuntimeInputDescribed &&
		identity.PackageID == p.PackageID && identity.Generation == p.Generation &&
		(prior.CorePackage == nil || p.Generation > prior.CorePackage.Generation) &&
		(prior.RuntimeInput == nil || (identity.RuntimeInstance == prior.RuntimeInput.RuntimeInstance &&
			identity.Generation > prior.RuntimeInput.Generation))
}
