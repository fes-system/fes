package fogcast

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

// discPrepareBudget covers unpacking the largest disc and writing it to a slow
// card.
const discPrepareBudget = 10 * time.Minute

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

// PrepareDisc copies a game's disc to the kit without touching the running
// core, so the menu can stay on screen until the disc is ready. The launch
// after it finds the copy. A game without such a disc needs no preparation.
func (s *Service) PrepareDisc(parent context.Context, gameID string) error {
	game, err := s.Game(parent, gameID)
	if err != nil {
		return err
	}
	if game.System != protocol.PsxPlatform {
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
	if _, err := s.directCDEntry(ctx, game); err != nil {
		return err
	}
	root, ok := s.libraryRoot(game.LibraryID)
	if !ok || root.System != game.System {
		return canonicalError(protocol.CodeROMNotFound, nil)
	}
	_, err = s.stagePsxDisc(ctx, gameID, root.Path, game.RelativePath)
	return err
}

// stagePsxDisc returns the kit's copy of a PlayStation disc, and makes one
// when the kit has none. Unpacking takes far longer than the rest of a launch,
// so it runs once: the stream is hashed on its way to the kit.
func (s *Service) stagePsxDisc(ctx context.Context, gameID, root, name string) (_ protocol.DiskImageStatus, resultErr error) {
	var none protocol.DiskImageStatus
	image, err := catalog.OpenPsxCD(root, name, s.discBIOSFile(protocol.PsxPlatform, s.psxBIOS, root, name))
	if err != nil {
		return none, discPrepareError(err)
	}
	defer image.Close()
	source, err := image.SourceKey(ctx)
	if err != nil {
		return none, discPrepareError(err)
	}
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
	if held.Staged && held.Size == image.Size {
		return held, nil
	}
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
	hash := sha256.New()
	progress := DiscProgress{GameID: gameID, TotalBytes: image.Size}
	started := progress
	s.discProgress.Store(&started)
	defer s.discProgress.Store(nil)
	staged, err := discs.StageDiscImage(ctx, source, image.Size, io.TeeReader(image, writerFunc(func(p []byte) (int, error) {
		progress.DoneBytes += int64(len(p))
		now := progress
		s.discProgress.Store(&now)
		return hash.Write(p)
	})))
	if err != nil {
		return none, kitDiskStagingError(err)
	}
	if !staged.Staged || staged.Size != image.Size || staged.SHA256 != hex.EncodeToString(hash.Sum(nil)) {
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
