package fogcast

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// discPrepareBudget covers unpacking the largest disc, a Dreamcast's, and
// writing it to a slow card.
const discPrepareBudget = 20 * time.Minute

// discImageClient is the kit surface that keeps game discs between launches.
type discImageClient interface {
	DiscImage(context.Context, string) (protocol.DiskImageStatus, error)
	StageDiscImage(context.Context, string, int64, io.Reader) (protocol.DiskImageStatus, error)
}

// DiscProgress is how much of a game's disc has been copied to the kit.
type DiscProgress struct {
	GameID     string `json:"game_id"`
	DoneBytes  int64  `json:"done_bytes"`
	TotalBytes int64  `json:"total_bytes"`
}

// DiscProgress reports the copy that is running, or a zero value. It takes no
// lock, so it answers while a launch holds the others.
func (s *Service) DiscProgress() DiscProgress {
	if p := s.discProgress.Load(); p != nil {
		return *p
	}
	return DiscProgress{}
}

// healthDuringDiscCopy asks the kit without waiting for the lifecycle, which a
// copy holds far longer than a health request may take. It leaves the
// connection's record alone.
func (s *Service) healthDuringDiscCopy(ctx context.Context) (protocol.Health, error) {
	s.targetMu.RLock()
	client, ok := s.selectedClientLocked()
	s.targetMu.RUnlock()
	if !ok {
		return protocol.Health{}, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	health, err := client.Health(ctx)
	if err != nil {
		return protocol.Health{}, canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return health, nil
}

// PrepareDisc copies a game's disc, or the hard disk and CD of a core entry,
// to the kit without touching the running core, so the menu can stay on screen
// until they are ready. The launch after it finds the copies. Any other game
// needs no preparation.
func (s *Service) PrepareDisc(parent context.Context, gameID string) error {
	game, err := s.Game(parent, gameID)
	if err != nil {
		return err
	}
	switch game.System {
	case catalog.CorePlatform:
		return s.prepareEntryDisks(parent, gameID)
	case protocol.PsxPlatform, protocol.AmigaCD32Platform, protocol.DreamcastPlatform, protocol.MegaCDPlatform, protocol.PceCDPlatform:
	default:
		return nil
	}
	ctx, cancel := serviceTimeout(parent, discPrepareBudget)
	defer cancel()
	release, err := s.acquireLifecycle(ctx)
	if err != nil {
		return err
	}
	defer release()
	s.discProgress.Store(&DiscProgress{GameID: gameID})
	defer s.discProgress.Store(nil)
	var selection directCDSelection
	if game.System != protocol.AmigaCD32Platform {
		if selection, err = s.directCDEntry(ctx, game); err != nil {
			return err
		}
	}
	root, game, ok := s.gameSource(game)
	if !ok || root.System != game.System {
		return canonicalError(protocol.CodeROMNotFound, nil)
	}
	switch game.System {
	case protocol.AmigaCD32Platform:
		_, err = s.stageCDImage(ctx, gameID, root.Path, game.RelativePath)
	case protocol.DreamcastPlatform:
		_, err = s.stageDreamcast(ctx, gameID, true)
	case protocol.MegaCDPlatform, protocol.PceCDPlatform:
		// What the stream holds depends on the package the launch will load.
		entry, err := s.boundDiscEntry(ctx, &selection)
		if err != nil {
			return err
		}
		inspection, err := s.installedCoreInspection(ctx, entry.PackageID)
		if err != nil {
			return err
		}
		media, _, err := s.readDirectCD(ctx, gameID, inspection.Descriptor)
		if err != nil {
			return err
		}
		return media.Close()
	default:
		_, err = s.stagePsxDisc(ctx, gameID, root.Path, game.RelativePath)
	}
	return err
}

// prepareEntryDisks copies the hard disk and the CD of a core entry. Anything
// the package does not take is left for the launch to refuse.
func (s *Service) prepareEntryDisks(parent context.Context, gameID string) error {
	release, err := s.acquireLifecycle(parent)
	if err != nil {
		return err
	}
	defer release()
	s.discProgress.Store(&DiscProgress{GameID: gameID})
	defer s.discProgress.Store(nil)
	entry, err := s.CoreEntry(parent, gameID)
	if err != nil {
		return err
	}
	var descriptor corepackage.Descriptor
	if entry.HasMedia() {
		inspection, err := s.installedCoreInspection(parent, entry.PackageID)
		if err != nil {
			return err
		}
		descriptor = inspection.Descriptor
	}
	for _, slot := range entry.Media {
		switch {
		case slot.Unit == protocol.AtaDiskUnit && slot.Role == protocol.HardDiskRole && protocol.DeclaresAtaDisk(descriptor):
			source, err := s.readHardDisk(parent, slot, entry.DiskGeometry, protocol.AtaDiskMaxBytesFor(descriptor))
			if err != nil {
				return err
			}
			err = s.prepareDiskImage(parent, gameID, source.disk.SHA256, source.disk.Size, HardDiskImportBudget(source.disk.Size), source.reader)
			if err = errors.Join(err, source.Close()); err != nil {
				return err
			}
		case slot.Unit == protocol.AtapiCdUnit && slot.Role == protocol.CDRole && protocol.DeclaresAtapiCd(descriptor):
			source, err := s.readLaunchCD(parent, slot)
			if err != nil {
				return err
			}
			err = s.prepareDiskImage(parent, gameID, source.cd.SHA256, source.cd.Size, CdImportBudget(source.cd.Size), source.reader)
			if err = errors.Join(err, source.Close()); err != nil {
				return err
			}
		}
	}
	return nil
}

// prepareDiskImage is stageDiskImage ahead of a launch, with its progress.
func (s *Service) prepareDiskImage(parent context.Context, gameID, sha string, size int64, budget time.Duration, image io.Reader) error {
	ctx, cancel := serviceTimeout(parent, max(hardDiskActivationBudget, budget))
	defer cancel()
	s.targetMu.RLock()
	client, ok := s.selectedClientLocked()
	s.targetMu.RUnlock()
	if !ok {
		return canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	machine, ok := client.(machineCoreClient)
	if !ok {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	return s.copyToKit(ctx, client, gameID, size, image, func(image io.Reader) error {
		return stageDiskImage(ctx, machine, sha, size, image)
	})
}

// copyToKit runs upload with image and reports how much of it was read.
func (s *Service) copyToKit(ctx context.Context, client serviceClient, gameID string, size int64, image io.Reader, upload func(io.Reader) error) (resultErr error) {
	// The copy needs the kit only while it runs. The launch claims it again.
	lease := kitLeaseOf(client)
	if lease != nil && !lease.Held() {
		defer func() {
			if !lease.Held() || s.kitLeaseBacksPlay(lease) {
				return
			}
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := lease.Release(releaseCtx); err != nil && resultErr == nil {
				resultErr = canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
			}
		}()
	}
	progress := DiscProgress{GameID: gameID, TotalBytes: size}
	started := progress
	s.discProgress.Store(&started)
	defer s.discProgress.Store(nil)
	return upload(io.TeeReader(image, writerFunc(func(p []byte) (int, error) {
		progress.DoneBytes += int64(len(p))
		now := progress
		s.discProgress.Store(&now)
		return len(p), nil
	})))
}

// folderDisc is the disc of an entry that KitHostEntry made for a scanned
// disc, or nil for any other entry. The kit holds its copy when this returns.
func (s *Service) folderDisc(parent context.Context, entry catalog.CoreEntry) (*cdSource, error) {
	source, ok := s.catalog.(interface {
		CoreEntryFolderDisc(context.Context, string) (string, error)
	})
	if !ok || entry.HasMedia() {
		return nil, nil
	}
	gameID, err := source.CoreEntryFolderDisc(parent, entry.GameID)
	if err != nil {
		return nil, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	if gameID == "" {
		return nil, nil
	}
	game, err := s.Game(parent, gameID)
	if err != nil {
		return nil, err
	}
	root, ok := s.libraryRoot(game.LibraryID)
	if !ok || !game.RootOnline || game.State != catalog.SourceStateAvailable {
		return nil, canonicalError(protocol.CodeROMNotFound, nil)
	}
	ctx, cancel := serviceTimeout(parent, discPrepareBudget)
	defer cancel()
	held, err := s.stageCDImage(ctx, gameID, root.Path, game.RelativePath)
	if err != nil {
		return nil, err
	}
	return &cdSource{cd: protocol.StagedCD{SHA256: held.SHA256, Size: held.Size}}, nil
}

// stageCDImage returns the kit's copy of a plain .iso, or of a .cue and its
// files as one FESCD01 image, and makes one when the kit has none.
func (s *Service) stageCDImage(ctx context.Context, gameID, root, name string) (protocol.DiskImageStatus, error) {
	path := filepath.Join(root, filepath.FromSlash(name))
	var source string
	var size int64
	var open func() (io.ReadCloser, error)
	if strings.EqualFold(filepath.Ext(path), ".cue") {
		plan, err := protocol.PlanCueDisc(path)
		if err != nil {
			return protocol.DiskImageStatus{}, err
		}
		if source, err = plan.SourceKey(); err != nil {
			return protocol.DiskImageStatus{}, discPrepareError(err)
		}
		size, open = plan.TotalBytes, func() (io.ReadCloser, error) { return protocol.OpenCueDiscStream(plan) }
	} else {
		info, err := os.Lstat(path)
		if err == nil && !info.Mode().IsRegular() {
			err = os.ErrInvalid
		}
		if err == nil {
			source, err = protocol.ISOSourceKey(path)
		}
		if err != nil {
			return protocol.DiskImageStatus{}, discPrepareError(err)
		}
		size, open = info.Size(), func() (io.ReadCloser, error) { return os.Open(path) }
	}
	if !protocol.AdmitAtapiCdSize(size) {
		return protocol.DiskImageStatus{}, protocol.CdImageRequestError()
	}
	return s.stageDisc(ctx, gameID, source, size, open)
}

// stagePsxDisc returns the kit's copy of a PlayStation disc, and makes one
// when the kit has none. Unpacking takes far longer than the rest of a launch,
// so it runs once: the stream is hashed on its way to the kit.
func (s *Service) stagePsxDisc(ctx context.Context, gameID, root, name string) (protocol.DiskImageStatus, error) {
	var none protocol.DiskImageStatus
	s.awaitSystemBIOS(ctx, protocol.PsxPlatform)
	image, err := catalog.OpenPsxCD(root, name, s.discBIOSFile(protocol.PsxPlatform, s.psxBIOS, root, name))
	if err != nil {
		return none, discPrepareError(err)
	}
	defer image.Close()
	return s.stageOpenDisc(ctx, gameID, image, nil)
}

// stageOpenDisc stages a disc stream with the boot ROMs in prefix before it.
// The digest it returns is the disc's own, which names the game's saves.
func (s *Service) stageOpenDisc(ctx context.Context, gameID string, image *catalog.PceCDImage, prefix []byte) (protocol.DiskImageStatus, error) {
	source, err := image.SourceKey(ctx)
	if err != nil {
		return protocol.DiskImageStatus{}, discPrepareError(err)
	}
	if len(prefix) != 0 {
		key := sha256.Sum256(append([]byte(source), prefix...))
		source = hex.EncodeToString(key[:])
	}
	return s.stageDisc(ctx, gameID, source, int64(len(prefix))+image.Size, func() (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(bytes.NewReader(prefix), image)), nil
	})
}

// stageDisc returns the kit's copy of the disc with the key source, and copies
// it there from open when the kit has none.
func (s *Service) stageDisc(ctx context.Context, gameID, source string, size int64, open func() (io.ReadCloser, error)) (protocol.DiskImageStatus, error) {
	var none protocol.DiskImageStatus
	s.targetMu.RLock()
	client, ok := s.selectedClientLocked()
	s.targetMu.RUnlock()
	if !ok {
		return none, canonicalError(protocol.CodeMiSTerUnavailable, nil)
	}
	discs, ok := client.(discImageClient)
	if !ok {
		return none, canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	held, err := discs.DiscImage(ctx, source)
	if err != nil {
		return none, kitDiskStagingError(err)
	}
	if held.Staged && held.Size == size {
		return held, nil
	}
	image, err := open()
	if err != nil {
		return none, discPrepareError(err)
	}
	defer image.Close()
	hash := protocol.NewDiscHash()
	var staged protocol.DiskImageStatus
	if err := s.copyToKit(ctx, client, gameID, size, image, func(image io.Reader) (err error) {
		if staged, err = discs.StageDiscImage(ctx, source, size, io.TeeReader(image, hash)); err != nil {
			return kitDiskStagingError(err)
		}
		return nil
	}); err != nil {
		return none, err
	}
	if !staged.Staged || staged.Size != size || staged.SHA256 != hash.Digest() {
		return none, canonicalError(protocol.CodeDigestMismatch, nil)
	}
	return staged, nil
}

func discPrepareError(err error) error {
	return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "prepare",
		Message: "could not prepare CD disc and BIOS: " + err.Error(), Cause: err}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
